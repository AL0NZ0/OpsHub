package ansible

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"sync"
	"time"

	"opshub/internal/crypto"
	"opshub/internal/store"
)

var ErrBusy = errors.New("执行队列已满，请稍后重试")

const (
	// 每个副本的并发执行数；多副本部署时总并发 = 副本数 × Workers。
	maxQueuedJobs     = 20
	heartbeatInterval = 2 * time.Second
	queuePollInterval = 600 * time.Millisecond
)

// Manager 是基于数据库队列的多副本 Ansible 执行器：
//   - Submit 只把任务写入 ansible_jobs(state=queued)，任意副本都能提交；
//   - 每个副本的 worker 用 FOR UPDATE SKIP LOCKED 领取任务，不会重复执行；
//   - 执行期间通过心跳续期 lease_until 并感知 cancel_requested，取消可在任意副本发起；
//   - 副本异常退出后，其它副本的 reaper 回收过期租约任务。
type Manager struct {
	Runner   Runner
	Workers  int // 每个副本的并发任务数，<=0 时默认 2
	db       *store.Store
	box      *crypto.Box
	workerID string
	ctx      context.Context
	stop     context.CancelFunc
	wg       sync.WaitGroup
	mu       sync.Mutex
	running  map[int64]context.CancelFunc // 仅记录本副本正在执行的任务
}

func NewManager(db *store.Store, box *crypto.Box, r Runner) *Manager {
	return &Manager{Runner: r, Workers: 2, db: db, box: box, running: map[int64]context.CancelFunc{}}
}

func newWorkerID() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "opshub"
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return host + "-" + strconv.Itoa(os.Getpid()) + "-" + hex.EncodeToString(b)
}

func (m *Manager) Start(ctx context.Context) error {
	if m.Workers <= 0 {
		m.Workers = 2
	}
	m.ctx, m.stop = context.WithCancel(ctx)
	m.workerID = newWorkerID()
	// 只回收租约已过期的 running 任务（崩溃遗留）；不触碰其它在线副本正在执行的任务。
	if _, err := m.db.RecoverStaleJobs(ctx); err != nil {
		m.stop()
		return err
	}
	for range m.Workers {
		m.wg.Go(m.workerLoop)
	}
	m.wg.Go(m.reaperLoop)
	return nil
}

func (m *Manager) Close() {
	if m.stop != nil {
		m.stop()
	}
	m.wg.Wait()
	if m.workerID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		n, err := m.db.RecoverWorkerJobs(ctx, m.workerID)
		if err != nil {
			log.Printf("关闭 Ansible 队列失败: %v", err)
		} else if n > 0 {
			log.Printf("关闭时仍有 %d 个 Ansible 任务未完成，已标记失败", n)
		}
	}
}

func (m *Manager) Submit(ctx context.Context, spec store.JobSpec, operator string) (int64, error) {
	if m.ctx == nil || m.ctx.Err() != nil {
		return 0, ErrBusy
	}
	n, err := m.db.CountQueuedJobs(ctx)
	if err != nil {
		return 0, err
	}
	if n >= maxQueuedJobs {
		return 0, ErrBusy
	}
	return m.db.CreateJob(ctx, spec, operator)
}

// Cancel 可在任意副本调用：本副本正在执行时直接终止进程，排队中或其它副本执行的任务通过数据库标记通知。
func (m *Manager) Cancel(id int64) bool {
	if m.ctx == nil || m.ctx.Err() != nil {
		return false
	}
	m.mu.Lock()
	cancel, local := m.running[id]
	m.mu.Unlock()
	if local {
		cancel()
		return true
	}
	ctx, done := context.WithTimeout(context.Background(), 4*time.Second)
	defer done()
	ok, err := m.db.CancelJob(ctx, id)
	if err != nil {
		log.Printf("取消 Ansible 任务 %d 失败: %v", id, err)
		return false
	}
	return ok
}

func (m *Manager) sleep(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-m.ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (m *Manager) workerLoop() {
	for m.ctx.Err() == nil {
		job, ok, err := m.db.ClaimJob(m.ctx, m.workerID)
		if err != nil {
			if m.ctx.Err() != nil {
				return
			}
			log.Printf("领取 Ansible 任务失败: %v", err)
			if !m.sleep(time.Second) {
				return
			}
			continue
		}
		if !ok {
			if !m.sleep(queuePollInterval) {
				return
			}
			continue
		}
		m.runJob(job)
	}
}

func (m *Manager) reaperLoop() {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			n, err := m.db.RecoverStaleJobs(ctx)
			cancel()
			if err != nil {
				log.Printf("回收过期 Ansible 任务失败: %v", err)
			} else if n > 0 {
				log.Printf("已回收 %d 个执行节点失联的 Ansible 任务", n)
			}
		}
	}
}

func (m *Manager) heartbeat(ctx context.Context, id int64, cancel context.CancelFunc, stop <-chan struct{}) {
	t := time.NewTicker(heartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-t.C:
			hctx, hcancel := context.WithTimeout(context.Background(), 4*time.Second)
			alive, cancelRequested, err := m.db.HeartbeatJob(hctx, id, m.workerID)
			hcancel()
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("Ansible 任务 %d 心跳失败: %v", id, err)
				}
				continue
			}
			if !alive || cancelRequested {
				cancel()
				return
			}
		}
	}
}

func (m *Manager) runJob(job store.Job) {
	id := job.ID
	ctx, cancel := context.WithCancel(m.ctx)
	m.mu.Lock()
	m.running[id] = cancel
	m.mu.Unlock()
	unregister := func() {
		m.mu.Lock()
		delete(m.running, id)
		m.mu.Unlock()
	}
	defer func() {
		unregister()
		cancel()
	}()

	hbStop := make(chan struct{})
	go m.heartbeat(ctx, id, cancel, hbStop)
	state, report := m.execute(ctx, job)
	close(hbStop)
	switch {
	case m.ctx.Err() != nil:
		state = "failed"
		report.Message = "服务已停止，请核对目标状态后执行"
	case errors.Is(ctx.Err(), context.Canceled):
		state = "cancelled"
		report.Message = "已停止执行，已完成的变更不会回滚，请核对目标状态"
	}
	unregister()
	for attempt := 0; attempt < 3; attempt++ {
		fctx, fcancel := context.WithTimeout(context.Background(), 4*time.Second)
		err := m.db.FinishJob(fctx, id, m.workerID, state, report)
		fcancel()
		if err == nil {
			return
		}
		log.Printf("Ansible 任务 %d 状态写入失败 (%s): %v", id, state, err)
		time.Sleep(time.Second)
	}
}

func (m *Manager) progress(id int64, report store.Report) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := m.db.UpdateJobProgress(ctx, id, m.workerID, report); err != nil && m.ctx.Err() == nil {
		log.Printf("Ansible 任务 %d 进度写入失败: %v", id, err)
	}
}

// jumper 把「目标主机的跳板链」解析成 Runner 需要的形态，并解密每一跳的凭据。
// 明文凭据只交给执行期的临时目录，不进任务记录、不打日志。
func (m *Manager) jumper(ctx context.Context) Jumper {
	return func(h store.Host) ([]JumpHop, error) {
		chain, err := m.db.JumpChain(ctx, h.JumpHostID)
		if err != nil {
			return nil, err
		}
		if len(chain) == 0 {
			return nil, nil
		}
		hops := make([]JumpHop, 0, len(chain))
		for i, jh := range chain {
			if jh.Username == "" {
				return nil, fmt.Errorf("跳板机 %s 未设置 SSH 登录用户", jh.Name)
			}
			credID := jh.JumpCredentialID
			if i == 0 {
				// 最近一跳用目标自己的跳板凭据。
				credID = h.JumpCredentialID
			}
			if credID == nil || *credID == "" {
				return nil, fmt.Errorf("跳板机 %s 未选择登录凭据", jh.Name)
			}
			cred, err := m.db.Credential(ctx, *credID)
			if err != nil {
				return nil, fmt.Errorf("跳板机 %s 的凭据不存在", jh.Name)
			}
			enc, err := m.db.CredentialCiphertext(ctx, cred)
			if err != nil {
				return nil, fmt.Errorf("跳板机 %s 的凭据已失效", jh.Name)
			}
			plain, err := m.box.Decrypt(enc)
			if err != nil {
				return nil, fmt.Errorf("无法解密跳板机 %s 的凭据", jh.Name)
			}
			hops = append(hops, JumpHop{Host: jh, Kind: cred.Kind, Secret: plain})
		}
		return hops, nil
	}
}

func (m *Manager) execute(ctx context.Context, job store.Job) (string, store.Report) {
	fail := func(msg string) (string, store.Report) { return "failed", store.Report{Message: msg} }
	id := job.ID
	spec := job.Spec
	ctx, cancel := context.WithTimeout(ctx, time.Duration(spec.Timeout)*time.Second)
	defer cancel()
	var ids []string
	versions := map[string]int{}
	for _, h := range spec.Hosts {
		ids = append(ids, h.ID)
		versions[h.ID] = h.Version
	}
	if len(ids) == 0 {
		return fail("目标主机已删除或无法读取，请重新选择")
	}
	hosts, err := m.db.Hosts(ctx, ids)
	if err != nil || len(hosts) != len(ids) {
		return fail("目标主机已删除或无法读取，请重新选择")
	}
	for _, h := range hosts {
		if !h.Enabled || h.Version != versions[h.ID] {
			return fail("主机配置已变更，请重新确认执行范围")
		}
	}
	// 自动登记主机公钥不改变版本，排队任务也应使用最新的信任记录。
	spec.Hosts = hosts
	enc, err := m.db.CredentialCiphertext(ctx, spec.Credential)
	if err != nil {
		return fail("凭据已变更或不可用，请重新选择")
	}
	secret, err := m.box.Decrypt(enc)
	if err != nil {
		return fail("无法解密凭据，请核对平台加密配置")
	}
	defer clear(secret)
	report := m.Runner.Run(ctx, spec, secret, m.jumper(ctx), func(r store.Report) { m.progress(id, r) })
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		report.Message = "任务超时，已停止控制进程，请核对目标状态"
		return "timeout", report
	}
	if report.Message != "" {
		return "failed", report
	}
	return "success", report
}
