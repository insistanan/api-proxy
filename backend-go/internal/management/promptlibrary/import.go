package promptlibrary

import (
	"context"
	"fmt"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func (s *Store) Import(ctx context.Context, inputs []Input) (ImportResult, error) {
	if len(inputs) == 0 || len(inputs) > MaxImport {
		return ImportResult{}, fmt.Errorf("%w: 单次导入须为 1–%d 条", ErrInvalid, MaxImport)
	}
	normalized := make([]Input, len(inputs))
	total := 0
	for i, input := range inputs {
		if input.Pinned {
			return ImportResult{}, fmt.Errorf("%w: 第 %d 条不能在导入时置顶，请导入后单独设置", ErrInvalid, i+1)
		}
		value, err := normalize(input)
		if err != nil {
			return ImportResult{}, fmt.Errorf("第 %d 条（%s）: %w", i+1, input.Title, err)
		}
		normalized[i] = value
		total += len(value.Content) + len(value.Title)
		for _, tag := range value.Tags {
			total += len(tag)
		}
	}
	if total > MaxPackageBytes {
		return ImportResult{}, fmt.Errorf("%w: 导入内容总量不能超过 8 MiB", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ImportResult{}, err
	}
	defer sqlitedb.Rollback(tx, "PromptLibrary")
	result := ImportResult{Entries: []Entry{}}
	for _, input := range normalized {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM prompts WHERE title=? AND content=?)`, input.Title, input.Content).Scan(&exists); err != nil {
			return ImportResult{}, err
		}
		if exists {
			result.Skipped++
			continue
		}
		entry, err := insert(ctx, tx, input)
		if err != nil {
			return ImportResult{}, err
		}
		result.Entries = append(result.Entries, entry)
		result.Added++
	}
	return result, tx.Commit()
}
