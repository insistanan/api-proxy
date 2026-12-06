package forest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/storage/sqlitedb"
	"time"
)

type Resources struct {
	Wood  int64 `json:"wood"`
	Seeds int64 `json:"seeds"`
	Dew   int64 `json:"dew"`
}

func readResources(ctx context.Context, db growthReader) (Resources, error) {
	var r Resources
	err := db.QueryRowContext(ctx, `SELECT COALESCE(SUM(wood),0),COALESCE(SUM(seeds),0),COALESCE(SUM(dew),0) FROM forest_resources`).Scan(&r.Wood, &r.Seeds, &r.Dew)
	return r, err
}

// 兑换和照料都须足额扣除；库存不足时不登记流水。
func spendResources(ctx context.Context, tx *sql.Tx, key string, cost Resources, shortage string) error {
	available, err := readResources(ctx, tx)
	if err != nil {
		return err
	}
	if available.Wood < cost.Wood || available.Seeds < cost.Seeds || available.Dew < cost.Dew {
		return fmt.Errorf("%w：%s", ErrInvalid, shortage)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO forest_resources VALUES(?,?,?,?)`, key, -cost.Wood, -cost.Seeds, -cost.Dew)
	return err
}

type Achievement struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Rarity      string `json:"rarity"`
	Target      int64  `json:"target"`
	Progress    int64  `json:"progress"`
	Points      int64  `json:"points"`
	UnlockedAt  int64  `json:"unlockedAt"`
	TreeID      int64  `json:"treeId"`
	Kind        string `json:"-"`
}

var achievements = []Achievement{
	{ID: "first", Name: "一粒种子的远行", Description: "种下第一棵树", Rarity: "初见", Target: 1, Points: 5},
	{ID: "grove", Name: "风有了形状", Description: "让 12 棵树在林风里相遇", Rarity: "精巧", Target: 12, Points: 15},
	{ID: "copse", Name: "一片小树林", Description: "让 96 棵树连成一片林子", Rarity: "珍藏", Target: RoundCapacity, Points: 30},
	{ID: "woodland", Name: "林海", Description: "让 768 棵树长成一片林海", Rarity: "传说", Target: RoundCapacity * 8, Points: 120},
	{ID: "focus", Name: "心流的回声", Description: "让一段专注的时光在林间生根", Rarity: "珍藏", Target: 1, Points: 10, Kind: "focus"},
	{ID: "rest", Name: "今天也要好好发呆", Description: "休息过后，种下第一棵休憩树", Rarity: "珍藏", Target: 1, Points: 10, Kind: "rest"},
	{ID: "rest-grove", Name: "闲着也是一种本事", Description: "让 12 棵休憩树一起晒太阳", Rarity: "稀有", Target: 12, Points: 45, Kind: "rest"},
}

func readAchievements(ctx context.Context, tx *sql.Tx) ([]Achievement, error) {
	counts := map[string]int64{}
	rows, err := tx.QueryContext(ctx, `SELECT kind,COUNT(*) FROM trees GROUP BY kind`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var kind string
		var n int64
		if err := rows.Scan(&kind, &n); err != nil {
			rows.Close()
			return nil, err
		}
		counts[kind] = n
		counts[""] += n
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	items := append([]Achievement{}, achievements...)
	unlocked := map[string][2]int64{}
	evRows, err := tx.QueryContext(ctx, `SELECT e.key,e.at_ms,COALESCE(t.tree_id,0) FROM forest_events e LEFT JOIN event_trees t ON t.event_key=e.key WHERE e.key LIKE 'achievement:%'`)
	if err != nil {
		return nil, err
	}
	for evRows.Next() {
		var key string
		var at, treeID int64
		if err := evRows.Scan(&key, &at, &treeID); err != nil {
			evRows.Close()
			return nil, err
		}
		unlocked[key] = [2]int64{at, treeID}
	}
	if err := errors.Join(evRows.Err(), evRows.Close()); err != nil {
		return nil, err
	}
	for i := range items {
		a := &items[i]
		a.Progress = min(a.Target, counts[a.Kind])
		if info, ok := unlocked["achievement:"+a.ID]; ok {
			a.UnlockedAt, a.TreeID = info[0], info[1]
		}
	}
	return items, nil
}

func settleAchievements(ctx context.Context, tx *sql.Tx) error {
	items, err := readAchievements(ctx, tx)
	if err != nil {
		return err
	}
	for _, a := range items {
		if a.UnlockedAt > 0 || a.Progress < a.Target {
			continue
		}
		var treeID, planted int64
		var treeDay string
		// 时间和定位都取跨过里程碑的目标树，不受批次或消费时间影响。
		if err := tx.QueryRowContext(ctx, `SELECT id,planted,day FROM trees WHERE (?='' OR kind=?) ORDER BY id LIMIT 1 OFFSET ?`, a.Kind, a.Kind, a.Target-1).Scan(&treeID, &planted, &treeDay); err != nil {
			return err
		}
		key := "achievement:" + a.ID
		if err := reward(ctx, tx, key, a.Points); err != nil {
			return err
		}
		if err := event(ctx, tx, key, treeDay, time.UnixMilli(planted), treeID, "成就解锁 · "+a.Name, a.Description); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO event_trees VALUES(?,?) ON CONFLICT(event_key) DO UPDATE SET tree_id=excluded.tree_id`, key, treeID); err != nil {
			return err
		}
	}
	return nil
}

const eventColumns = `rowid,key,COALESCE((SELECT tree_id FROM event_trees WHERE event_key=forest_events.key),0),at_ms,title,story,
COALESCE((SELECT points FROM rewards WHERE rewards.key=forest_events.key),0),
COALESCE((SELECT wood FROM forest_resources WHERE forest_resources.key=forest_events.key),0),
COALESCE((SELECT seeds FROM forest_resources WHERE forest_resources.key=forest_events.key),0),
COALESCE((SELECT dew FROM forest_resources WHERE forest_resources.key=forest_events.key),0),
COALESCE((SELECT damaged FROM event_outcomes WHERE event_key=forest_events.key),0),
COALESCE((SELECT destroyed FROM event_outcomes WHERE event_key=forest_events.key),0),
COALESCE((SELECT restored FROM event_outcomes WHERE event_key=forest_events.key),0),
COALESCE((SELECT away_days FROM event_outcomes WHERE event_key=forest_events.key),0),
COALESCE((SELECT risk_percent FROM event_outcomes WHERE event_key=forest_events.key),0)`

func scanEvent(row scanner, e *Event) error {
	return row.Scan(&e.Sequence, &e.ID, &e.TreeID, &e.At, &e.Title, &e.Story,
		&e.Effects.Points, &e.Effects.Wood, &e.Effects.Seeds, &e.Effects.Dew,
		&e.Effects.Damaged, &e.Effects.Destroyed, &e.Effects.Restored, &e.Effects.AwayDays, &e.Effects.RiskPercent)
}

type EventFeed struct {
	Instance string  `json:"instance"`
	Events   []Event `json:"events"`
	Cursor   int64   `json:"cursor"`
	More     bool    `json:"more"`
}

func (s *Store) Events(ctx context.Context, after int64) (EventFeed, error) {
	result := EventFeed{Events: []Event{}, Cursor: after}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer sqlitedb.Rollback(tx, "Forest")
	if err := tx.QueryRowContext(ctx, `SELECT value FROM forest_identity WHERE id=1`).Scan(&result.Instance); err != nil {
		return result, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+eventColumns+` FROM forest_events WHERE rowid>? AND quiet=0 ORDER BY rowid LIMIT 65`, after)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(result.Events) == 64 {
			result.More = true
			break
		}
		var e Event
		if err := scanEvent(rows, &e); err != nil {
			return result, err
		}
		result.Events = append(result.Events, e)
		result.Cursor = e.Sequence
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return result, err
	}
	if !result.More {
		if err := tx.QueryRowContext(ctx, `SELECT max(?,COALESCE(MAX(rowid),0)) FROM forest_events`, result.Cursor).Scan(&result.Cursor); err != nil {
			return result, err
		}
	}
	return result, tx.Commit()
}

func (s *Store) Event(ctx context.Context, id string) (Event, error) {
	var e Event
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return e, err
	}
	defer sqlitedb.Rollback(tx, "Forest")
	err = scanEvent(tx.QueryRowContext(ctx, `SELECT `+eventColumns+` FROM forest_events WHERE key=?`, id), &e)
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	if err != nil {
		return e, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT tree_id,before_state,after_state FROM event_affected_trees WHERE event_key=? ORDER BY tree_id`, id)
	if err != nil {
		return e, err
	}
	defer rows.Close()
	for rows.Next() {
		var tree AffectedTree
		if err := rows.Scan(&tree.TreeID, &tree.Before, &tree.After); err != nil {
			return e, err
		}
		e.Affected = append(e.Affected, tree)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return e, err
	}
	return e, tx.Commit()
}

func (s *Store) Tree(ctx context.Context, id int64) (Tree, error) {
	return readTree(ctx, s.db, id)
}

func readTree(ctx context.Context, db growthReader, id int64) (Tree, error) {
	var t Tree
	err := scanTree(db.QueryRowContext(ctx, `SELECT `+treeColumns+` FROM trees WHERE id=?`, id), &t)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}
