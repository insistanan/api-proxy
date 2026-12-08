package forest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type Tree struct {
	ID                int64   `json:"id"`
	Kind              string  `json:"kind"`
	Style             int     `json:"style"`
	Name              string  `json:"name"`
	X                 float64 `json:"x"`
	Y                 float64 `json:"y"`
	Variant           int64   `json:"variant"`
	Planted           int64   `json:"planted"`
	AssetVersion      int     `json:"assetVersion"`
	Accessory         string  `json:"accessory"`
	Condition         string  `json:"condition"`
	ConditionRevision int64   `json:"conditionRevision"`
}
type Discovery struct {
	Kind         string `json:"kind"`
	Style        int    `json:"style"`
	FirstPlanted int64  `json:"firstPlanted"`
}
type Event struct {
	Sequence int64          `json:"sequence"`
	ID       string         `json:"id"`
	TreeID   int64          `json:"treeId"`
	At       int64          `json:"at"`
	Title    string         `json:"title"`
	Story    string         `json:"story"`
	Effects  EventEffects   `json:"effects"`
	Affected []AffectedTree `json:"affected,omitempty"`
}
type Ornament struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Price       int64     `json:"price"`
	Level       int64     `json:"level"`
	Owned       bool      `json:"owned"`
	Category    string    `json:"category"`
	Description string    `json:"description"`
	Rarity      string    `json:"rarity"`
	Cost        Resources `json:"cost"`
	Kind        string    `json:"kind,omitempty"`
	Style       int       `json:"style"`
}

var catalog = []Ornament{
	{ID: "trail", Name: "林间踏石", Price: 15, Level: 3, Category: "landscape", Description: "把一串月白色石头铺向林间。", Rarity: "精巧", Cost: Resources{Wood: 8}},
	{ID: "watchtower", Name: "林间瞭望塔", Price: 80, Level: 8, Category: "landscape", Description: "站在中心空地的木塔上，望见新枝向远处延伸。", Rarity: "珍藏", Cost: Resources{Wood: 25, Seeds: 3}},
	{ID: "stele", Name: "星纹石碑", Price: 240, Level: 15, Category: "landscape", Description: "在林间起点，为走过的旅程留下一道星纹。", Rarity: "传说", Cost: Resources{Wood: 60, Dew: 6}},
	{ID: "maple", Name: "糖枫", Price: 45, Level: 5, Category: "species", Description: "掌形的叶片在秋日染上温暖的橙红。", Rarity: "珍藏", Cost: Resources{Seeds: 3}, Kind: "usage", Style: 4},
	{ID: "willow", Name: "垂柳", Price: 90, Level: 8, Category: "species", Description: "细长的枝条垂向林地，随风轻轻摇动。", Rarity: "稀有", Cost: Resources{Seeds: 5, Dew: 2}, Kind: "usage", Style: 5},
	{ID: "moon", Name: "月光桂", Price: 60, Level: 6, Category: "species", Description: "细小的浅色花朵藏在叶间，留下安静的香气。", Rarity: "稀有", Cost: Resources{Seeds: 3, Dew: 2}, Kind: "focus", Style: 4},
	{ID: "ginkgo", Name: "银杏", Price: 50, Level: 4, Category: "species", Description: "扇形叶片把休憩的时光染成浅金色。", Rarity: "珍藏", Cost: Resources{Seeds: 2, Dew: 4}, Kind: "rest", Style: 4},
	{ID: "ribbon", Name: "风的蝴蝶结", Price: 20, Level: 2, Category: "accessory", Description: "给喜欢的树系一枚柔和的珊瑚色丝带。", Rarity: "精巧", Cost: Resources{Wood: 4}},
	{ID: "fireflies", Name: "萤火星环", Price: 70, Level: 7, Category: "accessory", Description: "暖黄的光点在树冠前后缓缓浮动。", Rarity: "稀有", Cost: Resources{Seeds: 2, Dew: 3}},
}
var usageStyleLevels = [...]int64{1, 5, 15, 30}

func ornamentOwned(ctx context.Context, db growthReader, id string) (bool, error) {
	var owned bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM rewards WHERE key=?)`, "ornament:"+id).Scan(&owned)
	return owned, err
}

type World struct {
	Revision      int64            `json:"revision"`
	Tokens        int64            `json:"tokens"`
	Seed          int64            `json:"seed"`
	SeedGoal      int64            `json:"seedGoal"`
	Focus         int64            `json:"focus"`
	Rest          int64            `json:"rest"`
	Level         int64            `json:"level"`
	LevelProgress int64            `json:"levelProgress"`
	LevelGoal     int64            `json:"levelGoal"`
	Baseline      int64            `json:"baseline"`
	Points        int64            `json:"points"`
	Balance       int64            `json:"balance"`
	Counts        map[string]int64 `json:"counts"`
	Discoveries   []Discovery      `json:"discoveries"`
	Latest        *Tree            `json:"latest"`
	Timer         Timer            `json:"timer"`
	Ornaments     []Ornament       `json:"ornaments"`
	Milestones    []Event          `json:"milestones"`
	CatchingUp    bool             `json:"catchingUp"`
	SyncIssue     bool             `json:"syncIssue"`
	Resources     Resources        `json:"resources"`
	Achievements  []Achievement    `json:"achievements"`
	Ecology       Ecology          `json:"ecology"`
}

const treeColumns = `id,kind,style,name,x,y,variant,planted,asset_version,COALESCE((SELECT item FROM tree_accessories WHERE tree_id=trees.id),''),` + conditionSchemaColumn + `,COALESCE((SELECT revision FROM tree_condition WHERE tree_id=trees.id),0)`

type scanner interface{ Scan(...any) error }

func scanTree(row scanner, t *Tree) error {
	return row.Scan(&t.ID, &t.Kind, &t.Style, &t.Name, &t.X, &t.Y, &t.Variant, &t.Planted, &t.AssetVersion, &t.Accessory, &t.Condition, &t.ConditionRevision)
}
func (s *Store) World(ctx context.Context, now time.Time) (World, error) {
	w := World{Counts: newTreeCounts(), Ornaments: append([]Ornament{}, catalog...), SyncIssue: s.syncIssue.Load()}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return w, err
	}
	defer sqlitedb.Rollback(tx, "Forest")
	g, err := readGrowth(ctx, tx)
	if err != nil {
		return w, err
	}
	w.Tokens, w.Seed, w.SeedGoal, w.Focus, w.Rest = g.tokens, g.seed, g.seedGoal, g.focus, g.rest
	var boundary int64
	if err := tx.QueryRowContext(ctx, `SELECT revision,replay_cursor FROM forest_meta WHERE id=1`).Scan(&w.Revision, &boundary); err != nil {
		return w, err
	}
	w.CatchingUp = s.syncPending.Load() || g.pending() || g.cursor < boundary
	w.Level, w.LevelProgress, w.LevelGoal, w.Baseline = g.level, g.progress, g.goal, g.baseline
	w.Timer, err = readTimer(ctx, tx, now)
	if err != nil {
		return w, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(max(points,0)),0),COALESCE(SUM(points),0) FROM rewards`).Scan(&w.Points, &w.Balance); err != nil {
		return w, err
	}
	var tree Tree
	err = scanTree(tx.QueryRowContext(ctx, `SELECT `+treeColumns+` FROM trees ORDER BY id DESC LIMIT 1`), &tree)
	if err == nil {
		w.Latest = &tree
	} else if !errors.Is(err, sql.ErrNoRows) {
		return w, err
	}
	if err := readTreeCounts(ctx, tx, w.Counts, conditionSchemaColumn+`!='destroyed'`); err != nil {
		return w, err
	}
	w.Discoveries, err = queryDiscoveries(ctx, tx)
	if err != nil {
		return w, err
	}
	owned := map[string]bool{}
	oRows, err := tx.QueryContext(ctx, `SELECT key FROM rewards WHERE key LIKE 'ornament:%'`)
	if err != nil {
		return w, err
	}
	for oRows.Next() {
		var key string
		if err := oRows.Scan(&key); err != nil {
			oRows.Close()
			return w, err
		}
		owned[key] = true
	}
	if err := errors.Join(oRows.Err(), oRows.Close()); err != nil {
		return w, err
	}
	for i := range w.Ornaments {
		w.Ornaments[i].Owned = owned["ornament:"+w.Ornaments[i].ID]
	}
	w.Milestones, err = queryEvents(ctx, tx, `WHERE key LIKE 'round:%' OR key LIKE 'level:%' OR key LIKE 'ornament:%'`)
	if err != nil {
		return w, err
	}
	w.Resources, err = readResources(ctx, tx)
	if err != nil {
		return w, err
	}
	w.Achievements, err = readAchievements(ctx, tx)
	if err != nil {
		return w, err
	}
	w.Ecology, err = readEcology(ctx, tx)
	if err != nil {
		return w, err
	}
	return w, tx.Commit()
}

type listReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func queryList[T any](ctx context.Context, db listReader, scan func(scanner, *T) error, query string, args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []T{}
	for rows.Next() {
		var item T
		if err := scan(rows, &item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
func newTreeCounts() map[string]int64 { return map[string]int64{"usage": 0, "focus": 0, "rest": 0} }
func readTreeCounts(ctx context.Context, db listReader, counts map[string]int64, where string, args ...any) error {
	rows, err := db.QueryContext(ctx, `SELECT kind,COUNT(*) FROM trees WHERE `+where+` GROUP BY kind`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var count int64
		if err := rows.Scan(&kind, &count); err != nil {
			return err
		}
		counts[kind] = count
	}
	return rows.Err()
}
func queryDiscoveries(ctx context.Context, db listReader) ([]Discovery, error) {
	return queryList(ctx, db, func(row scanner, d *Discovery) error { return row.Scan(&d.Kind, &d.Style, &d.FirstPlanted) }, `SELECT kind,style,first_planted FROM discoveries ORDER BY kind,style`)
}
func queryTrees(ctx context.Context, db listReader, where string, args ...any) ([]Tree, error) {
	return queryList(ctx, db, scanTree, `SELECT `+treeColumns+` FROM trees `+where+` ORDER BY id LIMIT 200`, args...)
}
func queryEvents(ctx context.Context, db listReader, where string, args ...any) ([]Event, error) {
	return queryList(ctx, db, scanEvent, `SELECT `+eventColumns+` FROM forest_events `+where+` ORDER BY rowid DESC LIMIT 20`, args...)
}

type DayView struct {
	Trees  []Tree           `json:"trees"`
	Counts map[string]int64 `json:"counts"`
	Events []Event          `json:"events"`
}

func (s *Store) Day(ctx context.Context, day string, after int64) (DayView, error) {
	result := DayView{Counts: newTreeCounts()}
	if _, err := time.Parse("2006-01-02", day); err != nil {
		return result, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer sqlitedb.Rollback(tx, "Forest")
	result.Trees, err = queryTrees(ctx, tx, `WHERE day=? AND id>?`, day, after)
	if err != nil {
		return result, err
	}
	if err := readTreeCounts(ctx, tx, result.Counts, "day=?", day); err != nil {
		return result, err
	}
	result.Events, err = queryEvents(ctx, tx, `WHERE day=?`, day)
	if err != nil {
		return result, err
	}
	return result, tx.Commit()
}

type TreeEdit struct {
	Name      *string  `json:"name"`
	Style     *int     `json:"style"`
	X         *float64 `json:"x"`
	Y         *float64 `json:"y"`
	Accessory *string  `json:"accessory"`
}

func (s *Store) EditTree(ctx context.Context, id int64, edit TreeEdit, now time.Time) error {
	if edit.Name == nil && edit.Style == nil && edit.X == nil && edit.Y == nil && edit.Accessory == nil {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "Forest")
	t, err := readTree(ctx, tx, id)
	if err != nil {
		return err
	}
	if edit.Name != nil {
		t.Name = strings.TrimSpace(*edit.Name)
		if utf8.RuneCountInString(t.Name) > 30 {
			return ErrInvalid
		}
	}
	if edit.Style != nil {
		if err := validateTreeStyle(ctx, tx, t.Kind, *edit.Style); err != nil {
			return err
		}
		t.Style = *edit.Style
	}
	if edit.Accessory != nil {
		if *edit.Accessory != "" {
			valid := false
			for _, item := range catalog {
				if item.ID == *edit.Accessory && item.Category == "accessory" {
					valid = true
				}
			}
			owned, err := ornamentOwned(ctx, tx, *edit.Accessory)
			if err != nil {
				return err
			}
			if !valid || !owned {
				return ErrInvalid
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO tree_accessories VALUES(?,?) ON CONFLICT(tree_id) DO UPDATE SET item=excluded.item`, id, *edit.Accessory); err != nil {
			return err
		}
	}
	if edit.X != nil || edit.Y != nil {
		if edit.X == nil || edit.Y == nil {
			return ErrInvalid
		}
		p := Point{*edit.X, *edit.Y}
		var count int64
		var seed string
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),(SELECT terrain_seed FROM forest_meta WHERE id=1) FROM trees`).Scan(&count, &seed); err != nil {
			return err
		}
		_, zones, err := terrainFor(ctx, tx, seed, count, false, false, false)
		if err != nil {
			return err
		}
		if !validGround(p, forestRadius(count), zones) {
			return fmt.Errorf("%w：位置超出林地或压到地形", ErrInvalid)
		}
		neighbors, err := nearbyPoints(ctx, tx, p, id)
		if err != nil {
			return err
		}
		for _, other := range neighbors {
			if math.Hypot(p.X-other.X, p.Y-other.Y) < forestDensity(count).Spacing {
				return fmt.Errorf("%w：离其他树太近", ErrInvalid)
			}
		}
		t.X, t.Y = p.X, p.Y
		if _, err := tx.ExecContext(ctx, `INSERT INTO tree_positions(tree_id) VALUES(?) ON CONFLICT DO NOTHING`, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE trees SET name=?,style=?,x=?,y=?,cell_x=?,cell_y=? WHERE id=?`, t.Name, t.Style, t.X, t.Y, cell(t.X), cell(t.Y), id); err != nil {
		return err
	}
	if edit.Style != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO discoveries VALUES(?,?,?) ON CONFLICT DO NOTHING`, t.Kind, t.Style, now.UnixMilli()); err != nil {
			return err
		}
	}
	if err := bumpRevision(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}
func validateTreeStyle(ctx context.Context, db growthReader, kind string, style int) error {
	if style < 0 || style > 5 || (kind != "usage" && style > 4) {
		return ErrInvalid
	}
	if style < len(usageStyleLevels) {
		if kind != "usage" {
			return nil
		}
		g, err := readGrowth(ctx, db)
		if err != nil {
			return err
		}
		if g.level < usageStyleLevels[style] {
			return ErrInvalid
		}
		return nil
	}
	var id string
	for _, item := range catalog {
		if item.Category == "species" && item.Kind == kind && item.Style == style {
			id = item.ID
		}
	}
	owned, err := ornamentOwned(ctx, db, id)
	if err != nil {
		return err
	}
	if id == "" || !owned {
		return ErrInvalid
	}
	return nil
}
func (s *Store) Redeem(ctx context.Context, id string, now time.Time) error {
	var item Ornament
	for _, candidate := range catalog {
		if candidate.ID == id {
			item = candidate
			break
		}
	}
	if item.ID == "" {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "Forest")
	var owned bool
	var balance, level int64
	key := "ornament:" + id
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM rewards WHERE key=?),COALESCE(SUM(points),0),(SELECT level FROM growth WHERE id=1) FROM rewards`, key).Scan(&owned, &balance, &level); err != nil {
		return err
	}
	if owned {
		return tx.Commit()
	}
	if level < item.Level || balance < item.Price {
		return fmt.Errorf("%w：等级或成就点不足", ErrInvalid)
	}
	if err := spendResources(ctx, tx, key, item.Cost, "材料不足"); err != nil {
		return err
	}
	if err := reward(ctx, tx, key, -item.Price); err != nil {
		return err
	}
	if err := event(ctx, tx, key, s.usage.GrowthDate(now), now, 0, "兑换了"+item.Name, fmt.Sprintf("使用了 %d 点成就余额。", item.Price)); err != nil {
		return err
	}
	if item.Category == "landscape" {
		if err := bumpRevision(ctx, tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}
