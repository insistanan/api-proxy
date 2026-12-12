package forest

import (
	"context"
	"database/sql"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type Bounds struct {
	ForestRadius   float64 `json:"forestRadius"`
	MinTreeSpacing float64 `json:"minTreeSpacing"`
	LayoutTier     int     `json:"layoutTier"`
	TreeHeight     float64 `json:"treeHeight"`
}
type Companion struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	TreeID int64  `json:"treeId"`
	Round  int64  `json:"round"`
	At     int64  `json:"at"`
}
type Scene struct {
	Revision   int64       `json:"revision"`
	Bounds     Bounds      `json:"bounds"`
	Trees      []Tree      `json:"trees"`
	Companions []Companion `json:"companions"`
	Terrain    Terrain     `json:"terrain"`
	Exclusions []Exclusion `json:"exclusions"`
}

func (s *Store) Scene(ctx context.Context, since *int64) (*Scene, error) {
	return sqlitedb.ReadSnapshot(ctx, s.db, "Forest", (*Scene)(nil), func(tx *sql.Tx) (*Scene, error) {
		scene := &Scene{}
		var count int64
		var seed string
		if err := tx.QueryRowContext(ctx, `SELECT revision,terrain_seed,(SELECT COUNT(*) FROM trees) FROM forest_meta WHERE id=1`).Scan(&scene.Revision, &seed, &count); err != nil {
			return nil, err
		}
		if since != nil && *since == scene.Revision {
			return nil, nil
		}
		density := forestDensity(count)
		scene.Bounds = Bounds{ForestRadius: forestRadius(count), MinTreeSpacing: density.Spacing, LayoutTier: density.Tier, TreeHeight: density.Height}
		trees, err := sqlitedb.QueryList(ctx, tx, scanTree, `SELECT `+treeColumns+` FROM trees ORDER BY id`)
		if err != nil {
			return nil, err
		}
		scene.Trees = trees
		scene.Companions, err = sqlitedb.QueryList(ctx, tx, func(row scanner, c *Companion) error { return row.Scan(&c.ID, &c.Type, &c.TreeID, &c.Round, &c.At) }, `SELECT c.event_key,c.type,c.tree_id,c.round,e.at_ms FROM companions c JOIN forest_events e ON e.key=c.event_key WHERE c.type!='aphids' OR NOT EXISTS(SELECT 1 FROM companions next WHERE next.type='ladybug' AND next.round=c.round) ORDER BY e.rowid`)
		if err != nil {
			return nil, err
		}
		var trail, tower, stele bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM rewards WHERE key=?),
			EXISTS(SELECT 1 FROM rewards WHERE key=?), EXISTS(SELECT 1 FROM rewards WHERE key=?)`,
			"ornament:trail", "ornament:watchtower", "ornament:stele").Scan(&trail, &tower, &stele); err != nil {
			return nil, err
		}
		scene.Terrain, scene.Exclusions, err = terrainFor(ctx, tx, seed, count, trail, tower, stele)
		if err != nil {
			return nil, err
		}
		return scene, nil
	})
}
