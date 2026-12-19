package store

import (
	"context"
	"encoding/json"
	"time"
)

type AlertContactUser struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

func (s *Store) AlertContactUsers(ctx context.Context) ([]AlertContactUser, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,username FROM users WHERE NOT disabled ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []AlertContactUser{}
	for rows.Next() {
		var u AlertContactUser
		if err = rows.Scan(&u.ID, &u.Username); err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

type InboxItem struct {
	ID        int64           `json:"id"`
	Recipient string          `json:"recipient"`
	Event     string          `json:"event"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"createdAt"`
	ReadAt    *time.Time      `json:"readAt"`
}

func (s *Store) ListInbox(ctx context.Context, uid string, before int64, unreadOnly bool) ([]InboxItem, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,recipient,event,payload,created_at,read_at FROM alert_inbox
 WHERE user_id=$1 AND ($2::bigint=0 OR id<$2) AND (NOT $3::boolean OR read_at IS NULL) ORDER BY id DESC LIMIT 21`, uid, before, unreadOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InboxItem{}
	for rows.Next() {
		var item InboxItem
		if err = rows.Scan(&item.ID, &item.Recipient, &item.Event, &item.Payload, &item.CreatedAt, &item.ReadAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
func (s *Store) UnreadAlerts(ctx context.Context, uid string) (int, error) {
	var count int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM alert_inbox WHERE user_id=$1 AND read_at IS NULL`, uid).Scan(&count)
	return count, err
}

func (s *Store) ReadInbox(ctx context.Context, uid string, id int64, through bool) error {
	_, err := s.Pool.Exec(ctx, `UPDATE alert_inbox SET read_at=now() WHERE user_id=$1 AND (id=$2 OR ($3 AND id<$2)) AND read_at IS NULL`, uid, id, through)
	return err
}
