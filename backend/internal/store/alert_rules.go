package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	LockAlertRules      int64 = 0x4f5053480008
	LockAlertRuleEvents int64 = 0x4f5053480009
)

var ErrRuleConflict = errors.New("规则已被其他人更新，请刷新后重试")

type AlertRule struct {
	Alert         string            `json:"alert" yaml:"alert"`
	Expr          string            `json:"expr" yaml:"expr"`
	For           string            `json:"for,omitempty" yaml:"for,omitempty"`
	KeepFiringFor string            `json:"keep_firing_for,omitempty" yaml:"keep_firing_for,omitempty"`
	Labels        map[string]string `json:"labels,omitempty" yaml:"labels,omitempty"`
	Annotations   map[string]string `json:"annotations,omitempty" yaml:"annotations,omitempty"`
}

type AlertRuleGroup struct {
	Name     string            `json:"name" yaml:"name"`
	Interval string            `json:"interval,omitempty" yaml:"interval,omitempty"`
	Labels   map[string]string `json:"labels,omitempty" yaml:"labels,omitempty"`
	Rules    []AlertRule       `json:"rules" yaml:"rules"`
}

type AlertRuleFile struct {
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	DatasourceID   string           `json:"datasourceId"`
	DatasourceName string           `json:"datasourceName"`
	Enabled        bool             `json:"enabled"`
	Groups         []AlertRuleGroup `json:"groups"`
	States         []RuleStatus     `json:"states"`
	Switches       []RuleSwitch     `json:"switches"`
	CreatedAt      time.Time        `json:"createdAt"`
	UpdatedAt      time.Time        `json:"updatedAt"`
}

type RuleStatus struct {
	Group           string     `json:"group"`
	Alert           string     `json:"alert"`
	LastEvaluatedAt *time.Time `json:"lastEvaluatedAt,omitempty"`
	Error           string     `json:"error,omitempty"`
	Pending         int        `json:"pending"`
	Firing          int        `json:"firing"`
}

// RuleSwitch 是单条规则的启停开关。停用的规则会连同 alert_rule_checks 行一起清掉
// （以便把已触发实例转成恢复事件），所以前端不能靠 States 判断开关，必须单独下发。
// 只有被显式关闭过的规则才有行，未出现即视为启用。
type RuleSwitch struct {
	Group     string    `json:"group"`
	Alert     string    `json:"alert"`
	Enabled   bool      `json:"enabled"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type RuleSpec struct {
	Interval string            `json:"interval"`
	Labels   map[string]string `json:"labels,omitempty"`
	Rule     AlertRule         `json:"rule"`
}

type RuleInstance struct {
	Alert      Alert      `json:"alert"`
	ClearSince *time.Time `json:"clearSince,omitempty"`
}

func (i RuleInstance) Resolved(at time.Time) Alert {
	a := i.Alert
	a.Status, a.EndsAt = "resolved", &at
	return a
}

type RuleCheck struct {
	FileID, DatasourceID, Group string
	Version                     time.Time
	Spec                        RuleSpec
	Instances                   []RuleInstance
}

const ruleFileQuery = `SELECT f.id, f.name, f.datasource_id, d.name, f.enabled, f.groups, f.created_at, f.updated_at,
 COALESCE((SELECT jsonb_agg(jsonb_build_object(
    'group', group_name, 'alert', alert_name, 'lastEvaluatedAt', last_evaluated_at, 'error', error,
    'pending', pending, 'firing', firing) ORDER BY group_name, alert_name)
 FROM alert_rule_checks WHERE file_id=f.id), '[]'::jsonb),
 COALESCE((SELECT jsonb_agg(jsonb_build_object(
    'group', group_name, 'alert', alert_name, 'enabled', enabled, 'updatedAt', updated_at)
    ORDER BY group_name, alert_name)
 FROM alert_rule_switches WHERE file_id=f.id), '[]'::jsonb)
 FROM alert_rule_files f JOIN data_sources d ON d.id=f.datasource_id`

func scanRuleFile(row pgx.Row) (*AlertRuleFile, error) {
	f := &AlertRuleFile{}
	err := row.Scan(&f.ID, &f.Name, &f.DatasourceID, &f.DatasourceName, &f.Enabled, &f.Groups, &f.CreatedAt, &f.UpdatedAt, &f.States, &f.Switches)
	return f, err
}

func (s *Store) ListAlertRuleFiles(ctx context.Context) ([]*AlertRuleFile, error) {
	rows, err := s.Pool.Query(ctx, ruleFileQuery+" ORDER BY f.created_at DESC, f.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	files := []*AlertRuleFile{}
	for rows.Next() {
		file, err := scanRuleFile(rows)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, rows.Err()
}

// SaveAlertRuleFile 的 nil 参数表示删除。编辑和定时求值均先锁定文件再修改进度。
// 已停用的文件不保留定时检查。文件重命名或只改其它规则不会打断未改动的 for 计时。
func (s *Store) SaveAlertRuleFile(ctx context.Context, id string, input *AlertRuleFile) (*AlertRuleFile, error) {
	if (id == "" && input == nil) || (id != "" && !isUUID(id)) {
		return nil, ErrNotFound
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var previousDS string
	if id != "" {
		var version time.Time
		err = tx.QueryRow(ctx, `SELECT datasource_id,updated_at FROM alert_rule_files WHERE id=$1 FOR UPDATE`, id).Scan(&previousDS, &version)
		if isNoRows(err) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if input != nil && !input.UpdatedAt.IsZero() && !input.UpdatedAt.Equal(version) {
			return nil, ErrRuleConflict
		}
	}
	if input != nil {
		if id == "" {
			err = tx.QueryRow(ctx, `INSERT INTO alert_rule_files(name,datasource_id,enabled,groups) VALUES ($1,$2,$3,$4) RETURNING id`, input.Name, input.DatasourceID, input.Enabled, input.Groups).Scan(&id)
		} else {
			_, err = tx.Exec(ctx, `UPDATE alert_rule_files SET name=$2,datasource_id=$3,enabled=$4,groups=$5,updated_at=clock_timestamp() WHERE id=$1`, id, input.Name, input.DatasourceID, input.Enabled, input.Groups)
		}
		if err != nil {
			return nil, err
		}
	}

	// 只清理已变更的行。比较 jsonb 避免受空字段、排序和 YAML 排版影响。
	type key struct{ group, alert string }
	specs := map[key]RuleSpec{}
	if input != nil && input.Enabled {
		for _, g := range input.Groups {
			for _, r := range g.Rules {
				specs[key{g.Name, r.Alert}] = RuleSpec{g.Interval, g.Labels, r}
			}
		}
	}
	rows, err := tx.Query(ctx, `SELECT group_name,alert_name FROM alert_rule_checks WHERE file_id=$1`, id)
	if err != nil {
		return nil, err
	}
	old, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (key, error) {
		var k key
		e := row.Scan(&k.group, &k.alert)
		return k, e
	})
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	for _, k := range old {
		spec, exists := specs[k]
		var instances []RuleInstance
		err = tx.QueryRow(ctx, `DELETE FROM alert_rule_checks WHERE file_id=$1 AND group_name=$2 AND alert_name=$3
                AND ($4 OR spec<>$5::jsonb) RETURNING instances`, id, k.group, k.alert, !exists || input == nil || input.DatasourceID != previousDS, spec).Scan(&instances)
		if isNoRows(err) {
			delete(specs, k)
			continue
		}
		if err != nil {
			return nil, err
		}
		var resolved []Alert
		for _, i := range instances {
			if i.Alert.Status == "firing" {
				resolved = append(resolved, i.Resolved(now))
			}
		}
		if err = queueRuleEvents(ctx, tx, resolved); err != nil {
			return nil, err
		}

	}
	var saved *AlertRuleFile
	if input == nil {
		_, err = tx.Exec(ctx, `DELETE FROM alert_rule_files WHERE id=$1`, id)
	} else {
		for k, spec := range specs {
			if _, err = tx.Exec(ctx, `INSERT INTO alert_rule_checks(file_id,group_name,alert_name,spec) VALUES ($1,$2,$3,$4)`, id, k.group, k.alert, spec); err != nil {
				return nil, err
			}
		}
		// 规则改名或删除后开关记录会变成孤儿，顺手清掉，避免垃圾数据堆积。
		// 用「当前 YAML 声明的规则」而不是上面的 specs 做比对：specs 已被循环消费，
		// 且文件停用时为空，拿它比对会把开关一起删掉——而开关要跨文件启停保留。
		if len(input.Groups) > 0 {
			var groups, alerts []string
			for _, g := range input.Groups {
				for _, r := range g.Rules {
					groups = append(groups, g.Name)
					alerts = append(alerts, r.Alert)
				}
			}
			if _, err = tx.Exec(ctx, `DELETE FROM alert_rule_switches s WHERE s.file_id=$1
                AND NOT EXISTS (SELECT 1 FROM unnest($2::text[],$3::text[]) AS d(g,a)
                    WHERE d.g=s.group_name AND d.a=s.alert_name)`, id, groups, alerts); err != nil {
				return nil, err
			}
		}
		saved, err = scanRuleFile(tx.QueryRow(ctx, ruleFileQuery+" WHERE f.id=$1", id))
	}
	if err != nil {
		return nil, err
	}
	return saved, tx.Commit(ctx)
}

func (s *Store) DueRuleChecks(ctx context.Context, limit int) ([]RuleCheck, error) {
	rows, err := s.Pool.Query(ctx, `SELECT f.id,f.datasource_id,f.updated_at,c.group_name,c.spec,c.instances
        FROM alert_rule_checks c JOIN alert_rule_files f ON c.file_id=f.id
        LEFT JOIN alert_rule_switches s
            ON s.file_id=c.file_id AND s.group_name=c.group_name AND s.alert_name=c.alert_name
        WHERE f.enabled AND COALESCE(s.enabled,true) AND c.next_at<=now()
        ORDER BY c.next_at,c.file_id,c.group_name,c.alert_name LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (RuleCheck, error) {
		var c RuleCheck
		e := row.Scan(&c.FileID, &c.DatasourceID, &c.Version, &c.Group, &c.Spec, &c.Instances)
		return c, e
	})
}

// 查询不持数据库行锁。提交时复核文件版本与规则开关，丢弃已禁用/已编辑规则的迟到样本。
func (s *Store) ApplyRuleCheck(ctx context.Context, c RuleCheck, at, next time.Time, problem string, events []Alert) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// 开关也要在提交时复核：停用瞬间在途的那次查询结果若照常写入，
	// 会把刚恢复的告警重新点亮，看起来像开关没生效。
	var id string
	err = tx.QueryRow(ctx, `SELECT f.id FROM alert_rule_files f WHERE f.id=$1 AND f.enabled AND f.updated_at=$2
        AND COALESCE((SELECT enabled FROM alert_rule_switches
            WHERE file_id=f.id AND group_name=$3 AND alert_name=$4),true)
        FOR UPDATE`, c.FileID, c.Version, c.Group, c.Spec.Rule.Alert).Scan(&id)
	if isNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if problem != "" {
		_, err = tx.Exec(ctx, `UPDATE alert_rule_checks SET next_at=$4,last_evaluated_at=$5,error=$6
            WHERE file_id=$1 AND group_name=$2 AND alert_name=$3`, id, c.Group, c.Spec.Rule.Alert, next, at, problem)
	} else {
		firing := 0
		for _, i := range c.Instances {
			if i.Alert.Status == "firing" {
				firing++
			}
		}
		// Keep repeat notifications current without enqueuing another firing event.
		// Compare starts_at as well as fingerprint to exclude a previous incident.
		_, err = tx.Exec(ctx, `WITH updated AS (
            UPDATE alert_rule_checks SET next_at=$4,last_evaluated_at=$5,error='',
                instances=$6,pending=$7,firing=$8 WHERE file_id=$1 AND group_name=$2 AND alert_name=$3
            RETURNING instances
        )
        UPDATE alert_sources a SET summary=i->'alert'->>'summary', annotations=i->'alert'->'annotations',
            raw=i->'alert'->'raw',last_seen_at=now(),updated_at=now()
        FROM updated, jsonb_array_elements(updated.instances) i
        WHERE a.source='prometheus' AND a.status='firing' AND i->'alert'->>'status'='firing'
            AND NOT (i ? 'clearSince')
            AND a.fingerprint=i->'alert'->>'fingerprint' AND a.starts_at=(i->'alert'->>'startsAt')::timestamptz`,
			id, c.Group, c.Spec.Rule.Alert, next, at, c.Instances, len(c.Instances)-firing, firing)
		if err == nil {
			err = queueRuleEvents(ctx, tx, events)
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SetRuleSwitch 单独启停一条规则。停用时要渐进地退场：删掉它的进度行（下次启用
// 重新累计 for 计时），并把已触发的实例转成恢复事件，否则告警中心里那几条会一直
// 挂着「触发中」。启用只删开关行或写 enabled=true，不动进度，立即参与下一轮求值。
func (s *Store) SetRuleSwitch(ctx context.Context, fileID, group, alert string, enabled bool) (*AlertRuleFile, error) {
	if !isUUID(fileID) {
		return nil, ErrNotFound
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var current bool
	err = tx.QueryRow(ctx, `SELECT f.enabled FROM alert_rule_files f WHERE f.id=$1 FOR UPDATE`, fileID).Scan(&current)
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	// 规则是否存在要看 YAML 声明，不能看 alert_rule_checks：停用规则会把进度行删掉，
	// 用进度行判断会让「重新启用」必然 404。
	var spec RuleSpec
	var exists bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(
        SELECT 1 FROM alert_rule_files f, jsonb_array_elements(f.groups) g, jsonb_array_elements(g->'rules') r
        WHERE f.id=$1 AND g->>'name'=$2 AND r->>'alert'=$3)`, fileID, group, alert).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	var groups []AlertRuleGroup
	if err = tx.QueryRow(ctx, `SELECT groups FROM alert_rule_files WHERE id=$1`, fileID).Scan(&groups); err != nil {
		return nil, err
	}
	for _, g := range groups {
		if g.Name != group {
			continue
		}
		for _, r := range g.Rules {
			if r.Alert == alert {
				spec = RuleSpec{Interval: g.Interval, Labels: g.Labels, Rule: r}
			}
		}
	}
	if enabled {
		// 开关默认开启，启用时直接删行，避免为每条规则留一行无意义的记录。
		if _, err = tx.Exec(ctx, `DELETE FROM alert_rule_switches
            WHERE file_id=$1 AND group_name=$2 AND alert_name=$3`, fileID, group, alert); err != nil {
			return nil, err
		}
		// 停用时进度行被删了，启用要补回来，否则它永远不会被调度。
		if _, err = tx.Exec(ctx, `INSERT INTO alert_rule_checks(file_id,group_name,alert_name,spec)
            VALUES($1,$2,$3,$4) ON CONFLICT(file_id,group_name,alert_name) DO NOTHING`,
			fileID, group, alert, spec); err != nil {
			return nil, err
		}
	} else {
		if _, err = tx.Exec(ctx, `INSERT INTO alert_rule_switches(file_id,group_name,alert_name,enabled)
            VALUES($1,$2,$3,false) ON CONFLICT(file_id,group_name,alert_name)
            DO UPDATE SET enabled=false,updated_at=now()`, fileID, group, alert); err != nil {
			return nil, err
		}
		var instances []RuleInstance
		err = tx.QueryRow(ctx, `DELETE FROM alert_rule_checks
            WHERE file_id=$1 AND group_name=$2 AND alert_name=$3 RETURNING instances`,
			fileID, group, alert).Scan(&instances)
		if isNoRows(err) {
			// 并发下已被别处删除，开关已写入，按成功处理。
			err = nil
		} else if err != nil {
			return nil, err
		}
		now := time.Now().UTC()
		var resolved []Alert
		for _, i := range instances {
			if i.Alert.Status == "firing" {
				resolved = append(resolved, i.Resolved(now))
			}
		}
		if err = queueRuleEvents(ctx, tx, resolved); err != nil {
			return nil, err
		}
	}
	saved, err := scanRuleFile(tx.QueryRow(ctx, ruleFileQuery+" WHERE f.id=$1", fileID))
	if err != nil {
		return nil, err
	}
	return saved, tx.Commit(ctx)
}

func queueRuleEvents(ctx context.Context, tx pgx.Tx, events []Alert) error {
	if len(events) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO alert_rule_events(payload) SELECT value FROM jsonb_array_elements($1::jsonb)`, events)
	return err
}

// RuleEvent 只在告警中心确认接收后删除，崩溃重试沿用相同 fingerprint。
type RuleEvent struct {
	ID    int64
	Alert Alert
}

func (s *Store) RuleEvents(ctx context.Context, limit int) ([]RuleEvent, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,payload FROM alert_rule_events ORDER BY id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (RuleEvent, error) {
		var event RuleEvent
		e := row.Scan(&event.ID, &event.Alert)
		return event, e
	})
}
