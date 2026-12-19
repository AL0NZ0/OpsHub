package alerts

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"text/template"
	"text/template/parse"
)

type sampleData struct {
	Labels map[string]string
	Value  float64
}

// Only scalar substitutions and short pipelines are supported. No unbounded iteration,
// recursive templates, dynamic format widths or queries initiated by a template.
var ruleTemplateFunctions = template.FuncMap{
	"printf": func(format string, args ...any) (string, error) {
		out := fmt.Sprintf(format, args...)
		if len(out) > 4096 {
			return "", errors.New("格式化结果超过 4 KiB")
		}
		return out, nil
	},
	"humanize":           func(v float64) string { return humanizeRuleNumber(v, 1000) },
	"humanize1024":       func(v float64) string { return humanizeRuleNumber(v, 1024) },
	"humanizePercentage": func(v float64) string { return fmt.Sprintf("%.4g%%", v*100) },
	"humanizeDuration":   humanizeRuleDuration,
	"toUpper":            strings.ToUpper,
	"toLower":            strings.ToLower,
}

func humanizeRuleNumber(v, base float64) string {
	if v == 0 || math.IsInf(v, 0) || math.IsNaN(v) {
		return fmt.Sprintf("%.4g", v)
	}
	prefix := ""
	if base == 1000 && math.Abs(v) < 1 {
		for _, p := range []string{"m", "u", "n", "p", "f", "a", "z", "y"} {
			v *= base
			prefix = p
			if math.Abs(v) >= 1 {
				break
			}
		}
	} else {
		units := []string{"k", "M", "G", "T", "P", "E", "Z", "Y"}
		if base == 1024 {
			units = []string{"ki", "Mi", "Gi", "Ti", "Pi", "Ei", "Zi", "Yi"}
		}
		for _, p := range units {
			if math.Abs(v) < base {
				break
			}
			v /= base
			prefix = p
		}
	}
	return fmt.Sprintf("%.4g%s", v, prefix)
}

func humanizeRuleDuration(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) >= math.MaxInt64 {
		return fmt.Sprint(v)
	}
	if math.Abs(v) < 1 {
		return humanizeRuleNumber(v, 1000) + "s"
	}
	if math.Abs(v) < 60 {
		return fmt.Sprintf("%.4gs", v)
	}
	if v < 0 {
		return "-" + humanizeRuleDuration(-v)
	}
	s := int64(v)
	if s >= 86400 {
		return fmt.Sprintf("%dd %dh %dm %ds", s/86400, s/3600%24, s/60%60, s%60)
	}
	if s >= 3600 {
		return fmt.Sprintf("%dh %dm %ds", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%dm %ds", s/60, s%60)
}

var unsafeRuleFormat = regexp.MustCompile(`\*|[0-9]{4}`)

const ruleTemplateVars = `{{ $labels := .Labels }}{{ $value := .Value }}`

func compileRuleTemplate(text string) (*template.Template, error) {
	t, err := template.New("alert").Funcs(ruleTemplateFunctions).Option("missingkey=zero").Parse(ruleTemplateVars + text)
	if err != nil {
		return nil, err
	}
	if len(t.Templates()) > 1 || len(t.Tree.Root.Nodes) < 2 || len(t.Tree.Root.Nodes) > 128 {
		return nil, errors.New("模板不能定义子模板或超过 128 个文本与表达式片段")
	}
	for _, node := range t.Tree.Root.Nodes[2:] {
		if node.Type() == parse.NodeText {
			continue
		}
		action, ok := node.(*parse.ActionNode)
		if !ok || len(action.Pipe.Decl) > 0 || len(action.Pipe.Cmds) > 8 {
			return nil, errors.New("模板仅支持变量、格式化和简短管道")
		}
		for _, cmd := range action.Pipe.Cmds {
			if len(cmd.Args) > 10 {
				return nil, errors.New("模板参数过多")
			}
			for j, arg := range cmd.Args {
				switch n := arg.(type) {
				case *parse.IdentifierNode:
					if j != 0 {
						return nil, errors.New("不支持把函数作为参数")
					}
					switch n.Ident {
					case "printf":
						if len(cmd.Args) < 2 {
							return nil, errors.New("printf 需要格式字符串")
						}
						f, ok := cmd.Args[1].(*parse.StringNode)
						if !ok || len(f.Text) > 128 || unsafeRuleFormat.MatchString(f.Text) {
							return nil, errors.New("printf 需要短格式常量，宽度和精度不超过 3 位数字")
						}
					case "index", "len":
					default:
						if ruleTemplateFunctions[n.Ident] == nil {
							return nil, fmt.Errorf("不支持的模板函数 %s", n.Ident)
						}
					}
				case *parse.VariableNode, *parse.FieldNode, *parse.StringNode, *parse.NumberNode:
				default:
					return nil, errors.New("不支持嵌套管道、循环或子模板")
				}
			}
		}
	}
	return t, nil
}

type templateBuffer struct{ strings.Builder }

func (b *templateBuffer) Write(v []byte) (int, error) {
	if b.Len()+len(v) > 4096 {
		return 0, errors.New("渲染结果超过 4 KiB")
	}
	return b.Builder.Write(v)
}

type ruleField struct {
	literal string
	tmpl    *template.Template
}

func compileFields(fields map[string]string) (map[string]ruleField, error) {
	result := make(map[string]ruleField, len(fields))
	for k, v := range fields {
		field := ruleField{literal: v}
		if strings.Contains(v, "{{") {
			tmpl, err := compileRuleTemplate(v)
			if err != nil {
				return nil, fmt.Errorf("%s 模板错误：%w", k, err)
			}
			field.tmpl = tmpl
		}
		result[k] = field
	}
	return result, nil
}

func renderFields(fields map[string]ruleField, dst map[string]string, sample sampleData) error {
	for key, field := range fields {
		if field.tmpl == nil {
			dst[key] = field.literal
			continue
		}
		var b templateBuffer
		if err := field.tmpl.Execute(&b, sample); err != nil {
			return fmt.Errorf("%s 模板渲染失败，请检查变量和格式", key)
		}
		if strings.ContainsRune(b.String(), 0) {
			return fmt.Errorf("%s 渲染结果包含空字符", key)
		}
		dst[key] = b.String()
	}
	return nil
}
