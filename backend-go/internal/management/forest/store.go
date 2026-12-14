package forest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type UsageSource interface {
	Credits(context.Context, int64) ([]tokenusage.Credit, error)
	GrowthDate(time.Time) string
	GrowthBaseline(context.Context, time.Time) (int64, bool, error)
	GrowthReplayBoundary(context.Context) (cursor, at int64, err error)
	LatestGrowthUsage(context.Context) (int64, error)
	PreviousGrowthUsage(context.Context, int64) (int64, error)
}

const focusGoal int64 = 50 * 60000
const restGoal int64 = 10 * 60000

var ErrInvalid = errors.New("参数或操作无效")
var ErrConflict = errors.New("状态已变化，请刷新后重试")
var ErrNotFound = errors.New("森林记录不存在")

type Store struct {
	db           *sql.DB
	usage        UsageSource
	cancel       context.CancelFunc
	done         chan struct{}
	syncIssue    atomic.Bool
	syncPending  atomic.Bool
	syncInterval func() time.Duration
}

func Open(path string, usage UsageSource, syncInterval ...func() time.Duration) (*Store, error) {
	db, err := openDatabase(context.Background(), path, usage)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	interval := func() time.Duration { return 2 * time.Second }
	if len(syncInterval) > 0 && syncInterval[0] != nil {
		interval = syncInterval[0]
	}
	s := &Store{db: db, usage: usage, cancel: cancel, done: make(chan struct{}), syncInterval: interval}
	s.syncPending.Store(true)
	go s.consume(ctx)
	return s, nil
}
func (s *Store) Close() error { s.cancel(); <-s.done; return s.db.Close() }
func (s *Store) consume(ctx context.Context) {
	defer close(s.done)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-timer.C:
			if err := s.runTick(ctx, now); err != nil {
				log.Printf("[Forest-Growth] 成长结算中断，将从已提交位置重试: %v", err)
			}
			delay := s.syncInterval()
			if s.syncPending.Load() && !s.syncIssue.Load() {
				delay = 10 * time.Millisecond
			}
			timer.Reset(delay)
		}
	}
}

func (s *Store) runTick(ctx context.Context, now time.Time) error {
	var more bool
	var err error
	deadline := time.Now().Add(250 * time.Millisecond)
	for batch := 0; batch < 16 && ctx.Err() == nil; batch++ {
		more, err = s.advanceBatch(ctx, now)
		if err != nil || !more || time.Now().After(deadline) {
			break
		}
	}
	if err == nil {
		s.syncPending.Store(more)
	} else {
		s.syncPending.Store(true)
	}
	err = errors.Join(err, s.finishDueFocus(ctx, now))
	if err != nil && ctx.Err() == nil {
		if !s.syncIssue.Swap(true) {
			return err
		}
		return nil
	}
	if err == nil {
		s.syncIssue.Store(false)
	}
	return nil
}

func (s *Store) finishDueFocus(ctx context.Context, now time.Time) error {
	t, err := readTimer(ctx, s.db, now)
	if err != nil || t.Mode != "focus" || t.Due > t.ServerNow {
		return err
	}
	_, err = s.ChangeTimer(ctx, TimerCommand{Revision: t.Revision, Action: "finish-focus"}, now)
	if errors.Is(err, ErrConflict) {
		return nil
	}
	return err
}

type growth struct {
	cursor, tokens, seed, seedGoal, focus, rest, level, progress, goal, baseline, baselineAt, creditAt int64
	creditDay                                                                                          string
}
type growthReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readGrowth(ctx context.Context, db growthReader) (growth, error) {
	var g growth
	err := db.QueryRowContext(ctx, `SELECT cursor,tokens,seed_progress,seed_goal,focus,rest,level,level_progress,level_goal,baseline,baseline_at,credit_at,credit_day FROM growth WHERE id=1`).Scan(&g.cursor, &g.tokens, &g.seed, &g.seedGoal, &g.focus, &g.rest, &g.level, &g.progress, &g.goal, &g.baseline, &g.baselineAt, &g.creditAt, &g.creditDay)
	return g, err
}
func (g growth) save(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `UPDATE growth SET cursor=?,tokens=?,seed_progress=?,seed_goal=?,focus=?,rest=?,level=?,level_progress=?,level_goal=?,baseline=?,baseline_at=?,credit_at=?,credit_day=? WHERE id=1`, g.cursor, g.tokens, g.seed, g.seedGoal, g.focus, g.rest, g.level, g.progress, g.goal, g.baseline, g.baselineAt, g.creditAt, g.creditDay)
	return err
}
func (g growth) pending() bool { return g.seed >= g.seedGoal || g.progress >= g.goal }
func (s *Store) advance(ctx context.Context, now time.Time) error {
	_, err := s.advanceBatch(ctx, now)
	return err
}

// 每条事实先结清再读下一条。达到事务预算时保存该事实的日期和时间，重启后继续结清。
func (s *Store) advanceBatch(ctx context.Context, now time.Time) (bool, error) {
	if s.usage.GrowthDate(now) == "" {
		return false, nil
	}
	var cursor int64
	if err := s.db.QueryRowContext(ctx, `SELECT cursor FROM growth WHERE id=1`).Scan(&cursor); err != nil {
		return false, err
	}
	credits, err := s.usage.Credits(ctx, cursor)
	if err != nil {
		return false, err
	}
	return sqlitedb.TxResult(ctx, s.db, nil, "Forest", func(tx *sql.Tx) (bool, error) {
		g, err := readGrowth(ctx, tx)
		if err != nil {
			return false, err
		}
		auto, err := readAutoBreak(ctx, tx)
		if err != nil {
			return false, err
		}
		originalAuto := auto
		timer, err := readTimer(ctx, tx, now)
		if err != nil {
			return false, err
		}
		var replayUntil int64
		if err := tx.QueryRowContext(ctx, `SELECT replay_until FROM forest_meta WHERE id=1`).Scan(&replayUntil); err != nil {
			return false, err
		}
		activity, err := readActivityTracker(ctx, tx, replayUntil)
		if err != nil {
			return false, err
		}
		batch := growthBatch{budget: 128}
		if err := batch.settle(ctx, tx, &g); err != nil {
			return false, err
		}
		consumed := 0
		for _, credit := range credits {
			if credit.Cursor <= g.cursor {
				consumed++
				continue
			}
			if g.pending() || batch.budget == 0 {
				break
			}
			if credit.Tokens < 0 || credit.At <= 0 {
				return false, fmt.Errorf("用量 %d 的数量或发生时间无效", credit.Cursor)
			}
			at := time.UnixMilli(credit.At)
			day := s.usage.GrowthDate(at)
			if day == "" {
				return false, fmt.Errorf("用量 %d 无法确定账本日期", credit.Cursor)
			}
			if err := g.refreshBaseline(ctx, s.usage, at); err != nil {
				return false, err
			}
			if err := activity.record(ctx, tx, s.usage, credit, at); err != nil {
				return false, err
			}
			auto.credit(credit, timer.Mode != "" || timer.WaitStarted != 0, replayUntil)
			g.cursor, g.creditAt, g.creditDay = credit.Cursor, credit.At, day
			g.tokens += credit.Tokens
			g.seed += credit.Tokens
			g.progress += credit.Tokens
			if err := batch.settle(ctx, tx, &g); err != nil {
				return false, err
			}
			consumed++
		}
		if len(credits) == 0 && !g.pending() {
			if err := g.refreshBaseline(ctx, s.usage, now); err != nil {
				return false, err
			}
		}
		if err := activity.save(ctx, tx); err != nil {
			return false, err
		}
		if auto != originalAuto {
			if err := auto.save(ctx, tx); err != nil {
				return false, err
			}
		}
		if err := g.save(ctx, tx); err != nil {
			return false, err
		}
		if batch.planted {
			if err := settleAchievements(ctx, tx); err != nil {
				return false, err
			}
		}
		more := consumed < len(credits) || len(credits) >= tokenusage.GrowthCreditBatchSize || g.pending()
		return more, nil
	})
}

func (g *growth) refreshBaseline(ctx context.Context, usage UsageSource, at time.Time) error {
	interval := 7 * 24 * time.Hour
	if g.baseline == 0 {
		interval = 24 * time.Hour
	}
	if at.UnixMilli()-g.baselineAt < interval.Milliseconds() {
		return nil
	}
	value, available, err := usage.GrowthBaseline(ctx, at)
	if err != nil {
		return err
	}
	if available {
		g.baseline, g.baselineAt = value, at.UnixMilli()
	}
	return nil
}

// 积压和新用量共用一次事务的额度，升级优先于种树。
type growthBatch struct {
	budget  int
	planted bool
}

func (b *growthBatch) settle(ctx context.Context, tx *sql.Tx, g *growth) error {
	if !g.pending() {
		return nil
	}
	if g.creditAt <= 0 || g.creditDay == "" {
		return fmt.Errorf("成长积压缺少对应事实时间")
	}
	at := time.UnixMilli(g.creditAt)
	var today int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT tokens FROM growth_days WHERE day=?),0)`, g.creditDay).Scan(&today); err != nil {
		return err
	}
	for b.budget > 0 && g.progress >= g.goal {
		g.progress -= g.goal
		g.level++
		b.budget--
		g.goal = levelGoal(g.level, g.baseline)
		key := fmt.Sprintf("level:%d", g.level)
		if err := reward(ctx, tx, key, 3); err != nil {
			return err
		}
		if title := levelTitles[g.level]; title != "" {
			if err := event(ctx, tx, key, g.creditDay, at, 0, title, "新的树种会在接下来的生长中出现，口袋里也多了 3 点成就。"); err != nil {
				return err
			}
		}
	}
	for b.budget > 0 && g.seed >= g.seedGoal {
		g.seed -= g.seedGoal
		today += g.seedGoal
		b.budget--
		g.seedGoal = max(250000, today/12, g.baseline/12)
		if err := plant(ctx, tx, "usage", g.creditDay, at, g.level); err != nil {
			return err
		}
		b.planted = true
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO growth_days VALUES(?,?) ON CONFLICT(day) DO UPDATE SET tokens=excluded.tokens`, g.creditDay, today)
	return err
}

var levelTitles = map[int64]string{5: "风里多了松针的香气", 15: "白桦在林间舒展", 30: "花期悄悄到了"}

func levelGoal(level, baseline int64) int64 {
	if level < 5 {
		return 20000 + 180000*(level-1)*(level-1)
	}
	goal := int64(2000000) + 500000*(level-5)*(level-5)
	if level >= 20 && baseline > 0 {
		goal = max(goal, int64(float64(baseline)*(1.5+0.12*float64(level-20))))
	}
	return goal
}
func reward(ctx context.Context, tx *sql.Tx, key string, points int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO rewards VALUES(?,?) ON CONFLICT DO NOTHING`, key, points)
	return err
}

// treeID 只决定事件定位，伴生物关联单独持久化，避免受影响树改写定位时漂移。
func event(ctx context.Context, tx *sql.Tx, key, day string, now time.Time, treeID int64, title, story string) error {
	result, err := tx.ExecContext(ctx, `INSERT INTO forest_events(key,day,at_ms,quiet,title,story) SELECT ?,?,?,?<=replay_until,?,? FROM forest_meta WHERE id=1 ON CONFLICT DO NOTHING`, key, day, now.UnixMilli(), now.UnixMilli(), title, story)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	if treeID > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO event_trees VALUES(?,?)`, key, treeID); err != nil {
			return err
		}
	}
	kind, _, _ := strings.Cut(key, ":")
	switch kind {
	case "aphids", "ladybug", "bird", "squirrel", "mushrooms", "storm", "stones", "fireflies", "owl", "flower":
		if treeID > 0 {
			if _, err := tx.ExecContext(ctx, `INSERT INTO companions VALUES(?,?,?,?)`, key, kind, treeID, (treeID-1)/RoundCapacity); err != nil {
				return err
			}
			if err := bumpRevision(ctx, tx); err != nil {
				return err
			}
		}
	}
	return applyPatrolOutcome(ctx, tx, key, now)
}

func nearbyPoints(ctx context.Context, tx *sql.Tx, p Point, except int64) ([]Point, error) {
	return sqlitedb.QueryList(ctx, tx, func(row scanner, p *Point) error { return row.Scan(&p.X, &p.Y) }, `SELECT x,y FROM trees WHERE cell_x BETWEEN ? AND ? AND cell_y BETWEEN ? AND ? AND id!=?`, cell(p.X)-1, cell(p.X)+1, cell(p.Y)-1, cell(p.Y)+1, except)
}
func plant(ctx context.Context, tx *sql.Tx, kind, day string, now time.Time, level int64) error {
	var last int64
	var identity, seed string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0),(SELECT value FROM forest_identity WHERE id=1),(SELECT terrain_seed FROM forest_meta WHERE id=1) FROM trees`).Scan(&last, &identity, &seed); err != nil {
		return err
	}
	id := last + 1
	p, err := plantingPoint(ctx, tx, identity, seed, id)
	if err != nil {
		return err
	}
	variant := (id*7919 + 17) % 104729
	styles := int64(4)
	if kind == "usage" {
		styles = 1
		for _, unlocked := range usageStyleLevels[1:] {
			if level >= unlocked {
				styles++
			}
		}
	}
	choices := make([]int64, styles)
	for i := range choices {
		choices[i] = int64(i)
	}
	for _, item := range catalog {
		if item.Category != "species" || item.Kind != kind {
			continue
		}
		owned, err := ornamentOwned(ctx, tx, item.ID)
		if err != nil {
			return err
		}
		if owned {
			choices = append(choices, int64(item.Style))
		}
	}
	style := choices[variant%int64(len(choices))]
	if _, err := tx.ExecContext(ctx, `INSERT INTO trees(id,kind,style,day,planted,x,y,cell_x,cell_y,variant) VALUES(?,?,?,?,?,?,?,?,?,?)`, id, kind, style, day, now.UnixMilli(), p.X, p.Y, cell(p.X), cell(p.Y), variant); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO discoveries VALUES(?,?,?) ON CONFLICT DO NOTHING`, kind, style, now.UnixMilli()); err != nil {
		return err
	}
	if err := reward(ctx, tx, fmt.Sprintf("tree:%d", id), 1); err != nil {
		return err
	}
	flowerSeed, dew := int64(0), int64(0)
	if id%5 == 0 {
		flowerSeed = 1
	}
	if kind == "focus" {
		flowerSeed++
	}
	if kind == "rest" {
		dew = 2
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO forest_resources VALUES(?,?,?,?)`, fmt.Sprintf("tree:%d", id), 1, flowerSeed, dew); err != nil {
		return err
	}
	if err := bumpRevision(ctx, tx); err != nil {
		return err
	}
	round := (id - 1) / RoundCapacity
	count := (id-1)%RoundCapacity + 1
	if count == RoundCapacity {
		if err := event(ctx, tx, fmt.Sprintf("round:%d", round), day, now, id, "林地又添一片新荫", "九十六棵树连成了一片浓淡相间的绿意，新枝仍会继续向外生长。"); err != nil {
			return err
		}
	}
	if kind == "rest" {
		stories := []string{"榕树垂下细长的气根，在林间撑起安静的树荫。", "紫藤沿着枝干舒展，花穗在微风中轻轻摇晃。", "白玉兰的花朵停在枝头，空气里有淡淡的清香。", "卧枝松伸出低低的横枝，留下一处可以歇脚的树荫。", "银杏展开扇形的叶片，休息的时光染上了浅金色。"}
		if err := event(ctx, tx, fmt.Sprintf("rest-style:%d", style), day, now, id, "休憩林又添一种树", stories[style]); err != nil {
			return err
		}
	}
	if kind == "focus" {
		if err := event(ctx, tx, "focus-first", day, now, id, "银色枝条轻轻舒展", "认真投入的时光，在步道旁留下了一棵新树。"); err != nil {
			return err
		}
	}
	if kind == "usage" && style == 3 {
		if err := event(ctx, tx, "flower", day, now, id, "森林迎来第一次花期", "花开的地方成了巡护路线的新一站。"); err != nil {
			return err
		}
	}
	type tale struct{ kind, title, story string }
	tales := map[int64]tale{
		5:  {"aphids", "嫩叶间出现了小虫", "几片叶子留下了细小的缺口，巡护员记住了需要照料的枝条。"},
		8:  {"ladybug", "红点小队报到", "瓢虫沿着枝条出发，嫩叶间的小虫渐渐散去。"},
		12: {"bird", "林鸟捎来一只种子口袋", "它把三颗花种放在树杈上，衔走一根细枝，准备修补小巢。"},
		16: {"squirrel", "松鼠找到了新仓库", "它抱着松果绕了新树三圈，把种子藏进树根旁的落叶里。"},
		25: {"mushrooms", "雨后冒出了蘑菇", "树根旁撑起几把小伞，湿润的落叶留住了清晨的露水。"},
		40: {"storm", "大雨冲过林间步道", "积水卷走了一些枝木，也折弯了树枝。巡护员标出了需要照料的地方。"},
		44: {"stones", "雨后的步道铺上了踏石", "巡护员照料了被大雨折弯的树枝，又从湿地里捡回两根枝木。"},
		64: {"fireflies", "萤火照亮了林间", "天还没完全黑，新树周围已经有点点暖光在缓缓浮动。"},
		80: {"owl", "猫头鹰停在了枝头", "暮色漫进林间，一只猫头鹰静静守着这片新长成的树荫。"},
	}
	if t, ok := tales[count]; ok {
		return event(ctx, tx, fmt.Sprintf("%s:%d", t.kind, round), day, now, id, t.title, t.story)
	}
	return nil
}
