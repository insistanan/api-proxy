package forest

import (
	"context"
	"database/sql"
	"fmt"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type positionedTree struct {
	ID   int64
	Kind string
	Point
	Manual bool
}

func layoutTrees(ctx context.Context, tx *sql.Tx) ([]positionedTree, error) {
	return sqlitedb.QueryList(ctx, tx, func(row scanner, t *positionedTree) error {
		return row.Scan(&t.ID, &t.Kind, &t.X, &t.Y, &t.Manual)
	}, `SELECT id,kind,x,y,EXISTS(SELECT 1 FROM tree_positions WHERE tree_id=trees.id) FROM trees ORDER BY id`)
}

func reflowTrees(ctx context.Context, tx *sql.Tx, identity string, count int64, zones []Exclusion) error {
	trees, err := layoutTrees(ctx, tx)
	if err != nil {
		return err
	}
	grid := map[[2]int64][]Point{}
	add := func(p Point) { key := [2]int64{cell(p.X), cell(p.Y)}; grid[key] = append(grid[key], p) }
	for _, t := range trees {
		if t.Manual {
			add(t.Point)
		}
	}
	nearby := func(p Point) ([]Point, error) {
		var points []Point
		for x := cell(p.X) - 1; x <= cell(p.X)+1; x++ {
			for y := cell(p.Y) - 1; y <= cell(p.Y)+1; y++ {
				points = append(points, grid[[2]int64{x, y}]...)
			}
		}
		return points, nil
	}
	for _, tree := range trees {
		if tree.Manual {
			continue
		}
		p, err := placeTree(identity, tree.ID, count, zones, nearby)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE trees SET x=?,y=?,cell_x=?,cell_y=? WHERE id=?`, p.X, p.Y, cell(p.X), cell(p.Y), tree.ID); err != nil {
			return err
		}
		add(p)
	}
	return nil
}

func plantingPoint(ctx context.Context, tx *sql.Tx, identity, seed string, id int64) (Point, error) {
	_, zones, err := terrainFor(ctx, tx, seed, id, false, false, false)
	if err != nil {
		return Point{}, err
	}
	if forestDensity(id).Tier != forestDensity(id-1).Tier {
		if err := reflowTrees(ctx, tx, identity, id, zones); err != nil {
			return Point{}, err
		}
	}
	return placeTree(identity, id, id, zones, func(p Point) ([]Point, error) { return nearbyPoints(ctx, tx, p, 0) })
}

// 布局版本独立于成长 schema；迁移与重排同事务完成，失败时原坐标仍然可用。
func migrateLayout(ctx context.Context, tx *sql.Tx) error {
	var version int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT version FROM forest_layout WHERE id=1),0)`).Scan(&version); err != nil {
		return err
	}
	if version == 1 {
		return nil
	}
	if version != 0 {
		return fmt.Errorf("不支持的森林布局版本 %d", version)
	}
	var identity, seed string
	if err := tx.QueryRowContext(ctx, `SELECT value,terrain_seed FROM forest_identity JOIN forest_meta ON forest_meta.id=forest_identity.id`).Scan(&identity, &seed); err != nil {
		return err
	}
	trees, err := layoutTrees(ctx, tx)
	if err != nil {
		return err
	}
	for _, tree := range trees {
		if !legacyAutomatic(identity, tree) {
			if _, err := tx.ExecContext(ctx, `INSERT INTO tree_positions(tree_id) VALUES(?) ON CONFLICT DO NOTHING`, tree.ID); err != nil {
				return err
			}
		}
		// 手动树也需转换到新的固定大小格子。
		if _, err := tx.ExecContext(ctx, `UPDATE trees SET cell_x=?,cell_y=? WHERE id=?`, cell(tree.X), cell(tree.Y), tree.ID); err != nil {
			return err
		}
	}
	count := int64(len(trees))
	_, zones, err := terrainFor(ctx, tx, seed, count, false, false, false)
	if err != nil {
		return err
	}
	if err := reflowTrees(ctx, tx, identity, count, zones); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO forest_layout(id,version) VALUES(1,1)`); err != nil {
		return err
	}
	return bumpRevision(ctx, tx)
}
