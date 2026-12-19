package api

import (
	"context"
	"log"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"opshub/internal/alerts"
	"opshub/internal/store"
)

// 独立投递循环让慢数据源不会延迟已入队的触发或恢复。两类任务分别在多副本间选主。
func (s *Server) runAlertRules(ctx context.Context) {
	var workers sync.WaitGroup
	workers.Go(func() { s.ruleLoop(ctx, store.LockAlertRules, s.evaluateDueRules) })
	workers.Go(func() { s.ruleLoop(ctx, store.LockAlertRuleEvents, s.forwardRuleEvents) })
	workers.Wait()
}

func (s *Server) ruleLoop(ctx context.Context, key int64, run func(context.Context) (bool, error)) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		delay := 2 * time.Second
		unlock, ok, err := s.store.TryAdvisoryLock(ctx, key)
		if ok {
			var more bool
			more, err = run(ctx)
			unlock()
			if more {
				delay = 100 * time.Millisecond
			}
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("alert rule worker %x failed: %T", key, err)
			delay = 5 * time.Second
		}
		timer.Reset(delay)
	}
}

func (s *Server) evaluateDueRules(ctx context.Context) (bool, error) {
	const batch = 8
	checks, err := s.store.DueRuleChecks(ctx, batch)
	if err != nil {
		return false, err
	}
	var wg errgroup.Group
	wg.SetLimit(4)
	at := time.Now().UTC().Truncate(time.Microsecond)
	for _, check := range checks {
		wg.Go(func() error { return s.evaluateRule(ctx, check, at) })
	}
	return len(checks) == batch, wg.Wait()
}

func (s *Server) evaluateRule(ctx context.Context, c store.RuleCheck, at time.Time) error {
	rule, err := alerts.CompileRule(c.Spec)
	if err != nil {
		return s.store.ApplyRuleCheck(ctx, c, at, at.Add(time.Minute), err.Error(), nil)
	}
	var samples []alerts.RuleSample
	var problem string
	ds, err := s.store.GetDataSource(ctx, c.DatasourceID)
	if err != nil {
		problem = "无法读取告警数据源"
	} else if client, err := s.newRuleClient(ds); err != nil {
		problem = err.Error()
	} else {
		samples, problem = sampleRule(ctx, client, c.Spec.Rule.Expr, rule, at)
	}
	var events []store.Alert
	if problem == "" {
		events, err = rule.Advance(&c, at, samples)
		if err != nil {
			problem = err.Error()
		}
	}
	// Skip missed ticks rather than firing a burst of backfilled queries after a slow call.
	next := at.Add(rule.Interval)
	if now := time.Now().UTC(); next.Before(now) {
		next = now.Add(rule.Interval)
	}
	return s.store.ApplyRuleCheck(ctx, c, at, next, problem, events)
}

func (s *Server) forwardRuleEvents(ctx context.Context) (bool, error) {
	const batch = 50
	events, err := s.store.RuleEvents(ctx, batch)
	if err != nil {
		return false, err
	}
	for _, event := range events {
		if err = s.fwd.AcceptRuleEvent(ctx, event); err != nil {
			return false, err
		}
	}
	return len(events) == batch, nil
}
