package main

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"math/big"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"opshub/internal/api"
	"opshub/internal/config"
	"opshub/internal/crypto"
	"opshub/internal/kube"
	"opshub/internal/store"
	"opshub/internal/version"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DBURL)
	if err != nil {
		log.Fatalf("连接数据库失败（本地开发可 docker compose -f deploy/docker-compose.dev.yml up -d 启动 PostgreSQL；完整部署见 deploy/docker-compose.yml）: %v", err)
	}
	defer st.Close()

	if err := seedAdmin(ctx, cfg, st); err != nil {
		log.Fatalf("初始化管理员失败: %v", err)
	}

	box, err := crypto.NewBox(cfg.EncryptKey)
	if err != nil {
		log.Fatalf("初始化加密器失败: %v", err)
	}
	km := kube.NewManager(st, box)
	km.StartProber(ctx, 60*time.Second)

	srv := api.NewServer(cfg, st, box, km)
	if err := srv.Automation.Start(ctx); err != nil {
		log.Fatalf("初始化执行队列失败: %v", err)
	}
	defer srv.Automation.Close()
	srv.StartAlerts(ctx)
	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("OpsHub %s 启动，监听 %s", version.Version, cfg.Addr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("HTTP 服务异常退出: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("收到退出信号，优雅关闭中...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	_ = httpSrv.Shutdown(shutdownCtx)
	cancel()
	srv.FlushAudit(3 * time.Second)
}

// seedAdmin 在无用户时创建初始管理员。通过 advisory lock 串行化，多副本同时启动也只会创建一个。
func seedAdmin(ctx context.Context, cfg *config.Config, st *store.Store) error {
	return st.WithAdvisoryLock(ctx, store.LockSeedAdmin, func() error {
		n, err := st.CountUsers(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		password, generated := cfg.AdminPassword, false
		if password == "" {
			password, err = randomPassword(16)
			if err != nil {
				return err
			}
			generated = true
		}
		hash, err := crypto.HashPassword(password)
		if err != nil {
			return err
		}
		if _, err := st.CreateUser(ctx, cfg.AdminUsername, hash); err != nil {
			return err
		}
		if generated {
			log.Printf("已创建初始管理员账号: %s，随机初始密码: %s（仅本次启动打印一次，请登录后立即修改）", cfg.AdminUsername, password)
		} else {
			log.Printf("已创建初始管理员账号: %s（请登录后尽快修改密码）", cfg.AdminUsername)
		}
		return nil
	})
}

func randomPassword(n int) (string, error) {
	const chars = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	out := make([]byte, n)
	for i := range out {
		idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
		if err != nil {
			return "", err
		}
		out[i] = chars[idx.Int64()]
	}
	return string(out), nil
}
