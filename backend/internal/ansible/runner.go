package ansible

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh/knownhosts"

	"opshub/internal/store"
)

//go:embed opshub.py
var callback []byte

type Runner struct {
	Binary     string
	KnownHosts string
}

func NewRunner(bin, knownHosts string) Runner {
	if bin == "" {
		bin = "ansible-playbook"
		if _, err := os.Stat(".venv/bin/ansible-playbook"); err == nil {
			bin = ".venv/bin/ansible-playbook"
		}
	}
	if knownHosts == "" {
		home, _ := os.UserHomeDir()
		knownHosts = filepath.Join(home, ".ssh", "known_hosts")
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		return Runner{KnownHosts: knownHosts}
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return Runner{KnownHosts: knownHosts}
	}
	return Runner{Binary: path, KnownHosts: knownHosts}
}

func (r Runner) HasKnownHosts() bool {
	info, err := os.Stat(r.KnownHosts)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// JumpHop 是 Ansible 执行时用到的一跳跳板机：主机信息 + 已解密的凭据。
// 明文只存在于执行期的临时目录，不写入任务记录。
type JumpHop struct {
	Host   store.Host
	Kind   string
	Secret []byte
}

// Jumper 按目标主机返回它需要的跳板链（平台 → 最外层 → … → 目标）。
// 返回空切片表示直连。由调用方负责解析链路与解密凭据。
type Jumper func(h store.Host) ([]JumpHop, error)

// jumpEntry 描述 inventory 里一跳跳板机的连接参数。
type jumpEntry struct {
	alias    string
	host     store.Host
	keyFile  string
	password string
	parent   string // 上一跳的别名，空表示最外层
}

func jumpAlias(h store.Host) string {
	return "opshub-jump-" + strings.ReplaceAll(h.ID, "-", "")
}

// jumpPlan 汇总一次执行要用到的全部跳板信息，避免 inventory 与 ssh_config 各算一遍。
type jumpPlan struct {
	// byHost 目标主机 ID → 从最外层到最近一跳的链路。
	byHost map[string][]JumpHop
	// entries 去重后的跳板机连接参数（同一台跳板机被多台目标复用时只写一份）。
	entries []jumpEntry
	// prefix 别名 → 拨号到该跳板机时需要的前缀（密码认证时为 sshpass -f 文件）。
	prefix map[string]string
	// targets 需要经跳板的目标主机（按需写入 ssh_config，用于承载 ProxyCommand）。
	targets []store.Host
}

func buildJumpPlan(dir string, jumps map[string][]JumpHop) (*jumpPlan, error) {
	p := &jumpPlan{byHost: jumps, prefix: map[string]string{}}
	index := map[string]int{} // 别名 → entries 下标
	for _, chain := range jumps {
		parent := ""
		for _, hop := range chain {
			alias := jumpAlias(hop.Host)
			if i, ok := index[alias]; ok {
				// 已在计划里：只修正父子关系，不重复写文件。
				if parent != "" && p.entries[i].parent == "" {
					p.entries[i].parent = parent
				}
				parent = alias
				continue
			}
			e := jumpEntry{alias: alias, host: hop.Host, parent: parent}
			name := strings.ReplaceAll(hop.Host.ID, "-", "")
			if hop.Kind == "key" && len(hop.Secret) > 0 {
				path := filepath.Join(dir, "jump-"+name+".key")
				if err := os.WriteFile(path, hop.Secret, 0600); err != nil {
					return nil, err
				}
				e.keyFile = path
			} else {
				path := filepath.Join(dir, "jump-"+name+".pw")
				if err := os.WriteFile(path, hop.Secret, 0600); err != nil {
					return nil, err
				}
				e.password = path
				p.prefix[alias] = "sshpass -f " + path
			}
			index[alias] = len(p.entries)
			p.entries = append(p.entries, e)
			parent = alias
		}
	}
	return p, nil
}

// lastAlias 返回目标机上最近一跳的别名（ProxyCommand 要连的那台）。
func (p *jumpPlan) lastAlias(chain []JumpHop) string {
	if len(chain) == 0 {
		return ""
	}
	return jumpAlias(chain[len(chain)-1].Host)
}

// targetAlias 返回目标机在 ssh_config 里的别名。inventory 只指向这个别名，
// 地址、端口、ProxyCommand 全部由 ssh_config 提供，避免参数被 Ansible 二次切分。
func (p *jumpPlan) targetAlias(h store.Host) string {
	return "opshub-target-" + strings.ReplaceAll(h.ID, "-", "")
}

func (p *jumpPlan) pinnedKeys() []store.Host {
	out := make([]store.Host, 0, len(p.entries))
	for _, e := range p.entries {
		out = append(out, e.host)
	}
	return out
}

func inventory(spec store.JobSpec, plan *jumpPlan, configPath string) ([]byte, error) {
	type group struct {
		Hosts map[string]any `json:"hosts"`
	}
	groups := map[string]group{}
	for _, h := range spec.Hosts {
		if _, ok := groups[h.Group]; !ok {
			groups[h.Group] = group{Hosts: map[string]any{}}
		}
		trust := "-o UserKnownHostsFile=known_hosts"
		if h.HostKey != "" {
			trust = "-o UserKnownHostsFile=pinned_hosts -o GlobalKnownHostsFile=/dev/null"
		}
		common := trust
		address, port := h.Address, h.Port
		// 目标机需要经跳板时，把 ProxyCommand 写进 ssh_config 而不是命令行：
		//   - %h/%p 只有 ssh_config 会展开，写进命令行会原样交给 -W，
		//     ssh 报 "Bad stdio forwarding specification '%h:%p'"；
		//   - Ansible 会按 shlex 再切分 ssh_common_args，带空格的 ProxyCommand
		//     穿不过去，sshpass 会把 ssh 的 -F 当成自己的选项而报错。
		// 因此这里让 inventory 指向 ssh_config 里的目标别名，连接参数全部由配置文件给。
		if plan != nil {
			if chain := plan.byHost[h.ID]; len(chain) > 0 {
				address, port = plan.targetAlias(h), 0
				common += " -F " + configPath
			}
		}
		entry := map[string]any{"ansible_ssh_common_args": strings.TrimSpace(common), "ansible_host": address, "ansible_user": h.Username, "ansible_connection": "ssh"}
		if port != 0 {
			entry["ansible_port"] = port
		}
		groups[h.Group].Hosts[h.Name] = entry
	}
	return json.Marshal(map[string]any{"all": map[string]any{"children": groups}})
}

// renderSSHConfig 生成跳板机专用的 ssh_config。
//
// 密码不能出现在命令行（会暴露在 ps / 日志里），因此统一用 sshpass -f 从 0600 文件读取；
// 私钥写成临时文件并用 IdentitiesOnly 限定，避免误用运行环境里的其他密钥。
func (p *jumpPlan) render(configPath string) string {
	if p == nil || len(p.entries) == 0 {
		return ""
	}
	var b strings.Builder
	for _, e := range p.entries {
		fmt.Fprintf(&b, "Host %s\n  HostName %s\n  Port %d\n  User %s\n", e.alias, e.host.Address, e.host.Port, e.host.Username)
		if e.keyFile != "" {
			fmt.Fprintf(&b, "  IdentityFile %s\n  IdentitiesOnly yes\n  PubkeyAuthentication yes\n", e.keyFile)
		} else {
			// 密码认证：关闭公钥尝试，避免在跳板机上耗尽 MaxAuthTries。
			b.WriteString("  PubkeyAuthentication no\n")
		}
		b.WriteString("  StrictHostKeyChecking yes\n  UserKnownHostsFile pinned_hosts\n  GlobalKnownHostsFile /dev/null\n")
		if e.parent != "" {
			fmt.Fprintf(&b, "  ProxyCommand %s ssh -F %s -o StrictHostKeyChecking=yes -o IdentitiesOnly=yes -W %%h:%%p %s\n",
				p.prefix[e.parent], configPath, e.parent)
		}
		b.WriteString("\n")
	}
	// 目标机的连接参数也放进配置文件：ProxyCommand 里的 %h/%p 由 ssh 自己展开，
	// 命令行传参那条路已被证明不可靠（Ansible 会再切分一次）。
	for _, h := range p.targets {
		chain := p.byHost[h.ID]
		fmt.Fprintf(&b, "Host %s\n  HostName %s\n  Port %d\n", p.targetAlias(h), h.Address, h.Port)
		if last := p.lastAlias(chain); last != "" {
			fmt.Fprintf(&b, "  ProxyCommand %s ssh -F %s -o StrictHostKeyChecking=yes -o IdentitiesOnly=yes -W %%h:%%p %s\n",
				p.prefix[last], configPath, last)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// Ansible 控制进程只继承工具搜索路径，不传数据库连接串、平台加密密钥、SSH Agent 等。
func (r Runner) command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.Binary, args...)
	cmd.Dir = dir
	locale := "C.UTF-8"
	if runtime.GOOS == "darwin" {
		locale = "en_US.UTF-8"
	}
	cmd.Env = []string{
		"HOME=" + dir, "PATH=" + filepath.Dir(r.Binary) + ":" + os.Getenv("PATH"),
		"LANG=" + locale, "LC_ALL=" + locale, "PYTHONDONTWRITEBYTECODE=1", "PYTHONUNBUFFERED=1",
		"ANSIBLE_HOME=" + dir + "/.ansible", "ANSIBLE_CONFIG=" + dir + "/ansible.cfg",
		"ANSIBLE_NOCOLOR=1", "ANSIBLE_HOST_KEY_CHECKING=True", "ANSIBLE_RETRY_FILES_ENABLED=False",
		"ANSIBLE_CALLBACK_PLUGINS=" + dir + "/callback", "ANSIBLE_STDOUT_CALLBACK=opshub",
		"ANSIBLE_SSH_ARGS=-F /dev/null -o StrictHostKeyChecking=yes -o IdentitiesOnly=yes -o ControlMaster=no",
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 3 * time.Second
	return cmd
}

func (r Runner) prepare(dir string, spec store.JobSpec, plan *jumpPlan) error {
	// 跳板配置写在临时目录内，路径随任务走，执行结束随目录一起删除。
	cfgName := "ssh_config"
	if plan == nil || len(plan.entries) == 0 {
		cfgName = ""
	}
	inv, err := inventory(spec, plan, cfgName)
	if err != nil {
		return err
	}
	vars := spec.Vars
	if vars == nil {
		vars = map[string]any{}
	}
	extra, err := json.Marshal(vars)
	if err != nil {
		return err
	}
	if err = os.Mkdir(filepath.Join(dir, "callback"), 0700); err != nil {
		return err
	}
	for name, data := range map[string][]byte{
		"callback/opshub.py": callback, "ansible.cfg": []byte("[defaults]\n"),
		"inventory.json": inv, "playbook.yml": []byte(spec.Playbook.Content), "vars.json": extra,
	} {
		if err = os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			return err
		}
	}
	// 有跳板时才写 ssh_config；无跳板的执行与原来完全一致。
	if cfgName != "" {
		if err = os.WriteFile(filepath.Join(dir, cfgName), []byte(plan.render(filepath.Join(dir, cfgName))), 0600); err != nil {
			return err
		}
	}
	return nil
}

type diagnostic struct{ data bytes.Buffer }

func (d *diagnostic) Write(b []byte) (int, error) {
	if d.data.Len() < 16384 {
		d.data.Write(b[:min(len(b), 16384-d.data.Len())])
	}
	return len(b), nil
}

var unresolved = regexp.MustCompile(`couldn't resolve module/action '([a-zA-Z0-9_.]{1,160})'`)
var location = regexp.MustCompile(`(?i)(?:playbook\.yml:|line )(\d+)(?::|, column )(\d+)`)

func (d *diagnostic) reason() string {
	// 不回显 stderr、剧本片段或执行器路径。
	pos := location.FindStringSubmatch(d.data.String())
	if mod := unresolved.FindStringSubmatch(d.data.String()); mod != nil {
		prefix := ""
		if pos != nil {
			prefix = fmt.Sprintf("第 %s 行、第 %s 列：", pos[1], pos[2])
		}
		return prefix + "无法解析模块 " + mod[1] + "，请检查模块名或在执行镜像安装对应的 Collection"
	}
	if pos != nil {
		return fmt.Sprintf("请检查剧本第 %s 行、第 %s 列的语法、模块或参数", pos[1], pos[2])
	}
	return "Ansible 未能完成校验，请检查剧本语法、依赖模块和执行器环境"
}

func (r Runner) Syntax(ctx context.Context, play store.Playbook) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "opshub-check-")
	if err != nil {
		return errors.New("无法创建校验目录")
	}
	defer os.RemoveAll(dir)
	spec := store.JobSpec{Playbook: play, Hosts: []store.Host{{Name: "check_target", Group: "preview", Address: "127.0.0.1", Port: 22}}}
	if err = r.prepare(dir, spec, nil); err != nil {
		return errors.New("无法准备校验文件")
	}
	cmd := r.command(ctx, dir, "-i", "inventory.json", "--syntax-check", "playbook.yml")
	var stderr diagnostic
	cmd.Stderr = &stderr
	if err = cmd.Run(); err != nil {
		return errors.New(stderr.reason())
	}
	return nil
}

// Run 的回调在 stdout 读取协程内串行触发，返回前等待输出处理完毕。
// jumper 非空时会为每台目标主机解析跳板链，并据此生成 ssh_config 与 ProxyCommand。
func (r Runner) Run(ctx context.Context, spec store.JobSpec, secret []byte, jumper Jumper, publish func(store.Report)) store.Report {
	fail := func(msg string) store.Report { return store.Report{Message: msg} }
	dir, err := os.MkdirTemp("", "opshub-job-")
	if err != nil {
		return fail("无法创建执行目录")
	}
	defer os.RemoveAll(dir)
	jumps := map[string][]JumpHop{}
	if jumper != nil {
		for _, h := range spec.Hosts {
			chain, err := jumper(h)
			if err != nil {
				return fail("跳板机配置不可用：" + err.Error())
			}
			if len(chain) > 0 {
				jumps[h.ID] = chain
			}
		}
	}
	var plan *jumpPlan
	if len(jumps) > 0 {
		plan, err = buildJumpPlan(dir, jumps)
		if err != nil {
			return fail("无法准备跳板连接配置")
		}
		// 需要写入 ssh_config 的目标主机（只有这些需要 ProxyCommand 承载转发）。
		for _, h := range spec.Hosts {
			if len(plan.byHost[h.ID]) > 0 {
				plan.targets = append(plan.targets, h)
			}
		}
	}
	if err = r.prepare(dir, spec, plan); err != nil {
		return fail("无法准备执行文件")
	}
	var known []byte
	var pins strings.Builder
	useDefault := false
	// 跳板机的公钥也要固定，否则 Ansible 在拨跳板机时就会因未知主机而拒绝。
	pinned := spec.Hosts
	if plan != nil {
		pinned = append(append([]store.Host{}, spec.Hosts...), plan.pinnedKeys()...)
	}
	for _, h := range pinned {
		if h.HostKey == "" {
			useDefault = true
			continue
		}
		addr := knownhosts.Normalize(net.JoinHostPort(h.Address, strconv.Itoa(h.Port)))
		fmt.Fprintf(&pins, "%s %s\n", addr, h.HostKey)
	}
	if os.WriteFile(filepath.Join(dir, "pinned_hosts"), []byte(pins.String()), 0600) != nil {
		return fail("无法写入指定的主机公钥")
	}
	if useDefault && r.KnownHosts != "" {
		known, err = os.ReadFile(r.KnownHosts)
		if err != nil && !os.IsNotExist(err) {
			return fail("无法读取受信任的主机公钥文件")
		}
	}
	if os.WriteFile(filepath.Join(dir, "known_hosts"), known, 0600) != nil {
		return fail("无法准备受信任的主机公钥")
	}
	var aliases []string
	for _, h := range spec.Hosts {
		aliases = append(aliases, h.Name)
	}
	args := []string{"-i", "inventory.json", "--limit", strings.Join(aliases, ","), "--forks", strconv.Itoa(spec.Forks), "--extra-vars", "@vars.json"}
	if spec.Check {
		args = append(args, "--check")
	}
	if spec.Tags != "" {
		args = append(args, "--tags", spec.Tags)
	}
	if spec.Credential.Kind == "key" {
		if os.WriteFile(filepath.Join(dir, "identity"), secret, 0600) != nil {
			return fail("无法准备临时私钥")
		}
		args = append(args, "--private-key", filepath.Join(dir, "identity"), "--ssh-extra-args=-o PreferredAuthentications=publickey")
	} else {
		args = append(args, "--connection-password-file", "-", "--ssh-extra-args=-o PubkeyAuthentication=no")
	}
	cmd := r.command(ctx, dir, append(args, "playbook.yml")...)
	if spec.Credential.Kind == "password" {
		cmd.Stdin = bytes.NewReader(secret)
	}
	output := &stream{secret: string(secret), publish: publish, report: store.Report{Hosts: map[string]store.Recap{}}}
	var stderr diagnostic
	cmd.Stdout = output
	cmd.Stderr = &stderr
	err = cmd.Run()
	report := output.report
	switch {
	case ctx.Err() != nil:
		report.Message = "执行中止，请核对目标主机状态"
	case err != nil && len(report.Events) == 0:
		report.Message = stderr.reason()
	case err != nil:
		report.Message = "执行失败，请查看主机结果及事件详情"
	case !output.recap:
		report.Message = "未收到 Ansible 汇总，无法确认执行结果"
	case len(report.Hosts) == 0:
		report.Message = "没有执行任何任务，请检查 hosts、标签及任务列表"
	}
	return report
}

type stream struct {
	buf         []byte
	skip, recap bool
	secret      string
	last        time.Time
	publish     func(store.Report)
	report      store.Report
}

func (o *stream) Write(b []byte) (int, error) {
	for _, ch := range b {
		if ch == '\n' {
			if !o.skip && bytes.HasPrefix(o.buf, []byte("OPSHUB ")) {
				o.decode(o.buf[7:])
			}
			o.buf = o.buf[:0]
			o.skip = false
		} else if len(o.buf) < 128<<10 {
			o.buf = append(o.buf, ch)
		} else {
			o.skip = true
		}
	}
	return len(b), nil
}

func (o *stream) clean(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	if strings.Contains(s, "PRIVATE KEY") {
		return "[已隐藏]"
	}
	if o.secret != "" {
		s = strings.ReplaceAll(s, o.secret, "[已隐藏]")
	}
	return s
}

func (o *stream) decode(line []byte) {
	var e struct {
		store.Event
		Hosts map[string]store.Recap `json:"hosts"`
	}
	if json.Unmarshal(line, &e) != nil {
		return
	}
	if e.Status == "recap" && e.Hosts != nil {
		o.report.Hosts = e.Hosts
		o.recap = true
		return
	}
	if e.Host != "" {
		stats := o.report.Hosts[e.Host]
		switch e.Status {
		case "ok":
			stats.OK++
		case "changed":
			stats.OK++
			stats.Changed++
		case "failed":
			stats.Failed++
		case "skipped":
			stats.Skipped++
		case "unreachable":
			stats.Unreachable++
		case "ignored":
			stats.Ignored++
		}
		o.report.Hosts[e.Host] = stats
	}
	e.Time = time.Now()
	e.Task = o.clean(e.Task)
	e.Message = o.clean(e.Message)
	if len(o.report.Events) >= 500 {
		o.report.Events = o.report.Events[1:]
		o.report.Dropped++
	}
	o.report.Events = append(o.report.Events, e.Event)
	if o.publish != nil && time.Since(o.last) >= 750*time.Millisecond {
		o.publish(o.report)
		o.last = time.Now()
	}
}
