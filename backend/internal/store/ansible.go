package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Credential struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Version   int       `json:"version"`
	UpdatedAt time.Time `json:"updatedAt" db:"updated_at"`
}

type Host struct {
	Username string `json:"username"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Address  string `json:"address"`
	Port     int    `json:"port"`
	Group    string `json:"group" db:"group_name"`
	HostKey  string `json:"hostKey,omitempty" db:"host_key"`
	Enabled  bool   `json:"enabled"`
	Version  int    `json:"version"`
	// 公钥自动轮换痕迹：重装系统导致主机密钥变化时，凭据验证通过后由平台自动更新。
	KeyRotatedAt   *time.Time `json:"keyRotatedAt,omitempty" db:"key_rotated_at"`
	KeyRotateCount int        `json:"keyRotateCount" db:"key_rotate_count"`
	// 跳板机：先连到 JumpHostID 指定的主机，再由它转发到本机。留空表示直连。
	// 跳板机本身就是主机清单里的普通主机，可多级串联（每台各自再指向下一跳）。
	JumpHostID       *string   `json:"jumpHostId,omitempty" db:"jump_host_id"`
	JumpCredentialID *string   `json:"jumpCredentialId,omitempty" db:"jump_credential_id"`
	UpdatedAt        time.Time `json:"updatedAt" db:"updated_at"`
}

type Playbook struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Content     string    `json:"content,omitempty"`
	Version     int       `json:"version"`
	UpdatedAt   time.Time `json:"updatedAt" db:"updated_at"`
}

type JobSpec struct {
	Playbook   Playbook       `json:"playbook"`
	Credential Credential     `json:"credential"`
	Hosts      []Host         `json:"hosts,omitempty"`
	Count      int            `json:"count"`
	Check      bool           `json:"check"`
	Forks      int            `json:"forks"`
	Timeout    int            `json:"timeout"`
	Tags       string         `json:"tags"`
	Vars       map[string]any `json:"vars,omitempty"`
}

type Event struct {
	Time    time.Time `json:"time"`
	Status  string    `json:"status"`
	Host    string    `json:"host,omitempty"`
	Task    string    `json:"task,omitempty"`
	Message string    `json:"message,omitempty"`
}

type Recap struct {
	OK          int `json:"ok"`
	Changed     int `json:"changed"`
	Failed      int `json:"failed"`
	Unreachable int `json:"unreachable"`
	Skipped     int `json:"skipped"`
	Rescued     int `json:"rescued"`
	Ignored     int `json:"ignored"`
}

type Report struct {
	Events  []Event          `json:"events,omitempty"`
	Hosts   map[string]Recap `json:"hosts,omitempty"`
	Message string           `json:"message"`
	Dropped int              `json:"dropped"`
}

type Job struct {
	ID              int64      `json:"id"`
	Operator        string     `json:"operator"`
	Spec            JobSpec    `json:"spec"`
	State           string     `json:"state"`
	CancelRequested bool       `json:"cancelRequested,omitempty" db:"cancel_requested"`
	Report          Report     `json:"report"`
	CreatedAt       time.Time  `json:"createdAt" db:"created_at"`
	StartedAt       *time.Time `json:"startedAt" db:"started_at"`
	FinishedAt      *time.Time `json:"finishedAt" db:"finished_at"`
}

func selectRows[T any](ctx context.Context, s *Store, sql string, args ...any) ([]T, error) {
	rows, err := s.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[T])
}

func selectOne[T any](ctx context.Context, s *Store, sql string, args ...any) (T, error) {
	var zero T
	rows, err := s.Pool.Query(ctx, sql, args...)
	if err != nil {
		return zero, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[T])
}

const credFields = "id,name,kind,version,updated_at"

func (s *Store) Credentials(ctx context.Context) ([]Credential, error) {
	return selectRows[Credential](ctx, s, "SELECT "+credFields+" FROM credentials ORDER BY updated_at DESC")
}
func (s *Store) Credential(ctx context.Context, id string) (Credential, error) {
	return selectOne[Credential](ctx, s, "SELECT "+credFields+" FROM credentials WHERE id=$1", id)
}

func (s *Store) CredentialCiphertext(ctx context.Context, c Credential) ([]byte, error) {
	var data []byte
	err := s.Pool.QueryRow(ctx, "SELECT secret_enc FROM credentials WHERE id=$1 AND version=$2", c.ID, c.Version).Scan(&data)
	return data, err
}

func (s *Store) SaveCredential(ctx context.Context, v Credential, encrypted []byte) (Credential, error) {
	if v.ID == "" {
		return selectOne[Credential](ctx, s, `INSERT INTO credentials(name,username,kind,secret_enc) VALUES($1,'',$2,$3) RETURNING `+credFields, v.Name, v.Kind, encrypted)
	}
	return selectOne[Credential](ctx, s, `UPDATE credentials SET name=$1,secret_enc=COALESCE($2,secret_enc),version=version+1,updated_at=now()
        WHERE id=$3 AND kind=$4 AND version=$5 RETURNING `+credFields, v.Name, encrypted, v.ID, v.Kind, v.Version)
}

func (s *Store) Hosts(ctx context.Context, ids []string) ([]Host, error) {
	if ids == nil {
		return selectRows[Host](ctx, s, "SELECT * FROM ansible_hosts ORDER BY group_name,name")
	}
	return selectRows[Host](ctx, s, "SELECT * FROM ansible_hosts WHERE id=ANY($1::uuid[]) ORDER BY group_name,name", ids)
}

// 自动登记不改变配置版本，避免断开同一会话的后续 SFTP 请求。
// 并发首次连接只允许一个公钥胜出；旧编辑表单不能覆盖新登记的公钥。
func (s *Store) RememberHostKey(ctx context.Context, h Host, pin string) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE ansible_hosts SET host_key=$3,updated_at=now()
 WHERE id=$1 AND version=$2 AND enabled AND host_key='' AND $3<>''`, h.ID, h.Version, pin)
	if err != nil || tag.RowsAffected() == 1 {
		return err == nil, err
	}
	var match bool
	err = s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ansible_hosts WHERE id=$1 AND version=$2 AND enabled AND host_key=$3 AND $3<>'')`, h.ID, h.Version, pin).Scan(&match)
	return match, err
}

// RotateHostKey 把已保存的主机公钥替换为新公钥（重装系统后由平台自动完成）。
//
// 安全性来自三处约束：
//   - 只有 host_key 与传入的 expected（即将被替换的旧公钥）完全一致时才更新，
//     避免并发下把别人刚登记的另一个公钥覆盖掉；
//   - 只改 host_key 与轮换痕迹，不动 version，避免正在进行中的 SSH 会话/文件操作被判定为「主机已变更」而中断；
//   - 调用方必须先真正完成一次 SSH 认证，确认是「持有合法凭据的人」在访问，而不是仅凭密钥变化就无条件信任。
func (s *Store) RotateHostKey(ctx context.Context, hostID, expected, newPin string) (bool, error) {
	if strings.TrimSpace(expected) == "" || strings.TrimSpace(newPin) == "" || expected == newPin {
		return false, nil
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE ansible_hosts
   SET host_key=$3::text, key_rotated_at=now(), key_rotate_count=key_rotate_count+1, updated_at=now()
 WHERE id=$1::uuid AND enabled AND host_key=$2::text`, hostID, expected, newPin)
	if err != nil {
		return false, err
	}
	// 只有真正改了行才算成功。未命中说明传入的旧公钥与库中当前值不一致
	// （可能已被并发更新，或调用方拿的是过期快照），此时不能报告成功，
	// 否则会掩盖「用错了 expected」的问题，让公钥永远停在旧值上。
	return tag.RowsAffected() == 1, nil
}

func (s *Store) SaveHost(ctx context.Context, v Host, previousKey string) (Host, error) {
	if v.ID == "" {
		return selectOne[Host](ctx, s, `INSERT INTO ansible_hosts(name,address,port,group_name,enabled,host_key,username,jump_host_id,jump_credential_id)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING *`, v.Name, v.Address, v.Port, v.Group, v.Enabled, v.HostKey, v.Username, v.JumpHostID, v.JumpCredentialID)
	}
	return selectOne[Host](ctx, s, `UPDATE ansible_hosts SET name=$1,address=$2,port=$3,group_name=$4,enabled=$5,host_key=$8,username=$9,
		 jump_host_id=$11,jump_credential_id=$12,version=version+1,updated_at=now()
         WHERE id=$6 AND version=$7 AND (host_key=$10 OR host_key=$8) RETURNING *`,
		v.Name, v.Address, v.Port, v.Group, v.Enabled, v.ID, v.Version, v.HostKey, v.Username, previousKey, v.JumpHostID, v.JumpCredentialID)
}

// 一次 COPY 整批提交，任一行冲突即整批回滚。
func (s *Store) ImportHosts(ctx context.Context, hosts []Host) (int64, error) {
	return s.Pool.CopyFrom(ctx, pgx.Identifier{"ansible_hosts"}, []string{"name", "address", "port", "group_name", "enabled", "host_key", "username", "jump_host_id", "jump_credential_id"}, pgx.CopyFromSlice(len(hosts), func(i int) ([]any, error) {
		h := hosts[i]
		return []any{h.Name, h.Address, h.Port, h.Group, h.Enabled, h.HostKey, h.Username, h.JumpHostID, h.JumpCredentialID}, nil
	}))
}

func (s *Store) Playbooks(ctx context.Context) ([]Playbook, error) {
	return selectRows[Playbook](ctx, s, "SELECT id,name,description,'' AS content,version,updated_at FROM ansible_playbooks ORDER BY updated_at DESC")
}
func (s *Store) Playbook(ctx context.Context, id string) (Playbook, error) {
	return selectOne[Playbook](ctx, s, "SELECT * FROM ansible_playbooks WHERE id=$1", id)
}
func (s *Store) SavePlaybook(ctx context.Context, v Playbook) (Playbook, error) {
	if v.ID == "" {
		return selectOne[Playbook](ctx, s, `INSERT INTO ansible_playbooks(name,description,content) VALUES($1,$2,$3) RETURNING *`, v.Name, v.Description, v.Content)
	}
	return selectOne[Playbook](ctx, s, `UPDATE ansible_playbooks SET name=$1,description=$2,content=$3,version=version+1,updated_at=now()
        WHERE id=$4 AND version=$5 RETURNING *`, v.Name, v.Description, v.Content, v.ID, v.Version)
}

func (s *Store) DeleteAutomationItem(ctx context.Context, kind, id string, version int) error {
	tables := map[string]string{"hosts": "ansible_hosts", "playbooks": "ansible_playbooks", "credentials": "credentials"}
	table, ok := tables[kind]
	if !ok {
		return ErrNotFound
	}
	tag, err := s.Pool.Exec(ctx, "DELETE FROM "+table+" WHERE id=$1 AND version=$2", id, version)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}

const maxQueuedJobs = 20

var ErrQueueFull = errors.New("执行队列已满，请稍后重试")

type JobSubmission struct {
	ID     int64 `json:"id"`
	Reused bool  `json:"reused,omitempty"`
}

func (s *Store) CreateJob(ctx context.Context, spec JobSpec, operator string) (int64, error) {
	result, err := s.EnqueueJob(ctx, spec, operator)
	return result.ID, err
}

// 在同一事务里串行化提交，避免多个副本同时看到最后一个空位。
// 同一发起人重提完全相同的在途任务时，返回已有任务供跟踪。结束后可正常重跑。
func (s *Store) EnqueueJob(ctx context.Context, spec JobSpec, operator string) (JobSubmission, error) {
	var result JobSubmission
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", LockAnsibleQueue); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT id FROM ansible_jobs WHERE state IN ('queued','running')
			AND operator=$1 AND spec=$2 LIMIT 1`, operator, spec).Scan(&result.ID)
		if !errors.Is(err, pgx.ErrNoRows) {
			result.Reused = err == nil
			return err
		}
		err = tx.QueryRow(ctx, `INSERT INTO ansible_jobs(spec,operator,state)
			SELECT $1,$2,'queued' WHERE (SELECT count(*) FROM ansible_jobs WHERE state='queued') < $3
			RETURNING id`, spec, operator, maxQueuedJobs).Scan(&result.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrQueueFull
		}
		return err
	})
	return result, err
}

// jobCols 显式列出 API 结构字段，避免 0009 新增的队列内部列影响 RowToStructByName 扫描。
const jobCols = "id,operator,spec,state,cancel_requested,report,created_at,started_at,finished_at"

func (s *Store) Job(ctx context.Context, id int64) (Job, error) {
	return selectOne[Job](ctx, s, "SELECT "+jobCols+" FROM ansible_jobs WHERE id=$1", id)
}

type JobPage struct {
	Items  []Job          `json:"items"`
	Total  int            `json:"total"`
	Counts map[string]int `json:"counts"`
}

func (s *Store) Jobs(ctx context.Context, state, search string, page int) (JobPage, error) {
	var p JobPage
	const filter = ` FROM ansible_jobs WHERE ($1='' OR state=$1) AND ($2='' OR strpos(lower(spec->'playbook'->>'name'),lower($2))>0 OR id::text=$2)`
	err := s.Pool.QueryRow(ctx, "SELECT count(*)"+filter, state, search).Scan(&p.Total)
	if err != nil {
		return p, err
	}
	err = s.Pool.QueryRow(ctx, `SELECT COALESCE(jsonb_object_agg(state,n),'{}') FROM
        (SELECT state,count(*) AS n FROM ansible_jobs GROUP BY state) totals`).Scan(&p.Counts)
	if err != nil {
		return p, err
	}
	p.Items, err = selectRows[Job](ctx, s, `SELECT id,operator,state,cancel_requested,created_at,started_at,finished_at,
        (spec-'hosts'-'vars') #- '{playbook,content}' AS spec,'{}'::jsonb AS report`+filter+" ORDER BY id DESC LIMIT 15 OFFSET $3", state, search, (page-1)*15)
	return p, err
}

// ClaimJob 原子领取最早的一个排队任务：多副本并发调用时依靠 FOR UPDATE SKIP LOCKED
// 保证同一任务只会被一个副本领取。没有任务时返回 ok=false。
func (s *Store) ClaimJob(ctx context.Context, workerID string) (Job, bool, error) {
	job, err := selectOne[Job](ctx, s, `
		WITH next AS (
			SELECT id FROM ansible_jobs WHERE state='queued' ORDER BY id
			FOR UPDATE SKIP LOCKED LIMIT 1
		)
		UPDATE ansible_jobs j SET state='running', worker_id=$1,
			lease_until=now()+interval '30 seconds', started_at=COALESCE(started_at, now())
		FROM next WHERE j.id=next.id
		RETURNING j.id, j.operator, j.spec, j.state, j.cancel_requested, j.report, j.created_at, j.started_at, j.finished_at`, workerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, err
	}
	return job, true, nil
}

// CancelJob 取消排队任务，或为正在执行的任务置取消标记（由持有任务的副本通过心跳感知并终止进程）。
// 任务已结束或不存在时返回 false。
func (s *Store) CancelJob(ctx context.Context, id int64) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE ansible_jobs SET
		state = CASE WHEN state='queued' THEN 'cancelled' ELSE state END,
		finished_at = CASE WHEN state='queued' THEN now() ELSE finished_at END,
		cancel_requested = (state='running'),
		report = CASE WHEN state='queued' THEN report || '{"message":"已取消排队"}'::jsonb ELSE report END
		WHERE id=$1 AND state IN ('queued','running')`, id)
	return tag.RowsAffected() > 0, err
}

// HeartbeatJob 续期执行租约并读取取消标记；alive=false 表示任务已被其他副本回收或不再归本 worker。
func (s *Store) HeartbeatJob(ctx context.Context, id int64, workerID string) (alive, cancelRequested bool, err error) {
	err = s.Pool.QueryRow(ctx, `UPDATE ansible_jobs SET lease_until=clock_timestamp()+interval '30 seconds'
		WHERE id=$1 AND worker_id=$2 AND state='running' AND lease_until > clock_timestamp()
		RETURNING cancel_requested`, id, workerID).Scan(&cancelRequested)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, cancelRequested, nil
}

func (s *Store) UpdateJobProgress(ctx context.Context, id int64, workerID string, report Report) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE ansible_jobs SET report=$3
		WHERE id=$1 AND worker_id=$2 AND state='running' AND lease_until > clock_timestamp()`, id, workerID, report)
	if err == nil && tag.RowsAffected() == 0 {
		return errors.New("任务已结束或已被回收")
	}
	return err
}

func (s *Store) FinishJob(ctx context.Context, id int64, workerID, state string, report Report) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE ansible_jobs SET state=$3, report=$4, finished_at=now(),
		lease_until=NULL, worker_id='', cancel_requested=false
		WHERE id=$1 AND worker_id=$2 AND state='running' AND lease_until > clock_timestamp()`, id, workerID, state, report)
	if err == nil && tag.RowsAffected() == 0 {
		return errors.New("任务已结束或已被回收")
	}
	return err
}

// RecoverStaleJobs 回收租约已过期的 running 任务（执行副本崩溃/失联），不影响其它副本正在执行的任务。
func (s *Store) RecoverStaleJobs(ctx context.Context) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE ansible_jobs SET state='failed', finished_at=now(),
		worker_id='', lease_until=NULL, cancel_requested=false,
		report=report || '{"message":"执行节点异常中断，请核对目标状态后重试"}'::jsonb
		WHERE state='running' AND (lease_until IS NULL OR lease_until < now())`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// RecoverWorkerJobs 在副本优雅关闭时收尾仍标记为 running 的本副本任务。
func (s *Store) RecoverWorkerJobs(ctx context.Context, workerID string) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE ansible_jobs SET state='failed', finished_at=now(),
		worker_id='', lease_until=NULL, cancel_requested=false,
		report=report || '{"message":"服务已停止，请核对目标状态后执行"}'::jsonb
		WHERE worker_id=$1 AND state='running'`, workerID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
