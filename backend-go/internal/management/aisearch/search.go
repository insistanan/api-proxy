package aisearch

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/storage/sqlitedb"
	"math"
	"slices"
	"sort"
	"strings"
)

const (
	smartTargetMin      = 5
	smartTargetMax      = 10
	expandBatchSize     = 120
	expandBatchChars    = 14000
	expandMaxCandidates = 600
	expandConcurrency   = 3
)

type Item struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Content  string   `json:"content"`
	Tags     []string `json:"tags"`
	Group    string   `json:"group"`
	Category string   `json:"category"`
}

type Request struct {
	Scope      string   `json:"scope"`
	Query      string   `json:"query"`
	Mode       string   `json:"mode"`
	Items      []Item   `json:"items"`
	Candidates []string `json:"candidates"`
	LocalOnly  bool     `json:"localOnly,omitempty"`
	Expand     bool     `json:"expand,omitempty"`
}

type Response struct {
	Semantic    bool              `json:"semantic"`
	CanExpand   bool              `json:"canExpand,omitempty"`
	DocCount    int               `json:"docCount"`
	SelectedIDs []string          `json:"selectedIds"`
	Reasons     map[string]string `json:"reasons"`
	Answer      string            `json:"answer"`
	Warning     string            `json:"warning,omitempty"`
}

type Call func(context.Context, string, string) (string, error)

func (s *Store) Rank(ctx context.Context, req Request, src *Source, call Call) (Response, error) {
	result := Response{SelectedIDs: []string{}, Reasons: map[string]string{}}
	if len(tokens(req.Query)) == 0 {
		return result, fmt.Errorf("请输入可搜索的文字或数字")
	}

	mode := req.Mode
	if mode == "" {
		mode = "smart"
	}
	switch mode {
	case "keyword":
		return s.rankKeyword(ctx, req)
	case "smart":
		return s.rankSmart(ctx, req, src, call)
	case "expand", "deep":
		return s.rankExpand(ctx, req, call)
	default:
		return result, fmt.Errorf("不支持的搜索模式")
	}
}

func (s *Store) rankKeyword(ctx context.Context, req Request) (Response, error) {
	result := Response{SelectedIDs: []string{}, Reasons: map[string]string{}}
	docs, err := s.bm25Search(ctx, req.Scope, req.Query, false, 0)
	if err != nil {
		return result, err
	}
	fillSelection(&result, docs)
	result.Answer = fmt.Sprintf("关键词 · 匹配 %d 条记录", result.DocCount)
	return result, nil
}

func (s *Store) rankSmart(ctx context.Context, req Request, src *Source, call Call) (Response, error) {
	result := Response{SelectedIDs: []string{}, Reasons: map[string]string{}}
	selected, err := s.bm25Search(ctx, req.Scope, req.Query, true, smartTargetMax)
	if err != nil {
		return result, err
	}
	seen := make(map[int64]bool, len(selected))
	for _, d := range selected {
		seen[d.row] = true
	}

	usedVector := false
	if len(selected) < smartTargetMax && src != nil && (!req.LocalOnly || src.Channel == "local") {
		sim, vecErr := s.nearest(ctx, req.Scope, req.Query, *src)
		if vecErr != nil {
			result.Warning = "语义搜索不可用，已继续检索：" + vecErr.Error()
		} else if sim != nil {
			result.Semantic = true
			usedVector = true
			vecIDs := filterVectorHits(sim, src.Model)
			need := make([]int64, 0, smartTargetMax-len(selected))
			for _, id := range vecIDs {
				if seen[id] {
					continue
				}
				seen[id] = true
				need = append(need, id)
				if len(selected)+len(need) >= smartTargetMax {
					break
				}
			}
			if len(need) > 0 {
				extra, loadErr := s.loadDocsByIDs(ctx, req.Scope, need, false)
				if loadErr != nil {
					return result, loadErr
				}
				selected = append(selected, extra...)
			}
		}
	}

	if len(selected) < smartTargetMax && call != nil {
		total, countErr := s.countScopeDocs(ctx, req.Scope)
		if countErr != nil {
			return result, countErr
		}
		if total > len(selected) {
			if req.Expand {
				expanded, expandErr := s.finishExpand(ctx, req.Scope, req.Query, selected, result.Warning, call)
				expanded.Semantic = usedVector
				return expanded, expandErr
			}
			result.CanExpand = true
		}
	}

	fillSelection(&result, selected)
	label := "全文初筛"
	if usedVector {
		label = "全文 + 向量"
	}
	result.Answer = fmt.Sprintf("%s · 匹配 %d 条记录", label, result.DocCount)
	return result, nil
}

func (s *Store) rankExpand(ctx context.Context, req Request, call Call) (Response, error) {
	result := Response{SelectedIDs: []string{}, Reasons: map[string]string{}}
	existing, err := s.loadDocsByRefs(ctx, req.Scope, req.Candidates)
	if err != nil {
		return result, err
	}
	if len(existing) >= smartTargetMax {
		existing = existing[:smartTargetMax]
		fillSelection(&result, existing)
		result.Answer = fmt.Sprintf("智能搜索 · 匹配 %d 条记录", result.DocCount)
		return result, nil
	}
	if call == nil {
		return result, fmt.Errorf("请在搜索设置中选择 AI 模型或启用全局 AI")
	}
	return s.finishExpand(ctx, req.Scope, req.Query, existing, "", call)
}

func (s *Store) finishExpand(ctx context.Context, scope, query string, existing []document, priorWarning string, call Call) (Response, error) {
	result := Response{SelectedIDs: []string{}, Reasons: map[string]string{}, Warning: priorWarning}
	excluded := make([]int64, 0, len(existing))
	for _, d := range existing {
		excluded = append(excluded, d.row)
	}
	remaining, err := s.loadRemainingDocs(ctx, scope, excluded, expandMaxCandidates)
	if err != nil {
		return result, err
	}
	if len(remaining) == 0 {
		fillSelection(&result, existing)
		result.Answer = fmt.Sprintf("智能搜索 · 匹配 %d 条记录", result.DocCount)
		return result, nil
	}

	maxAdd := smartTargetMax - len(existing)
	added, warn, err := expandByIntent(ctx, scope, query, existing, remaining, maxAdd, call)
	if err != nil {
		return result, err
	}
	result.Warning = joinWarnings(result.Warning, warn)

	combined := make([]document, 0, len(existing)+len(added))
	combined = append(combined, existing...)
	for _, picked := range added {
		combined = append(combined, picked.doc)
		if len(picked.doc.refs) > 0 {
			result.Reasons[picked.doc.refs[0]] = picked.reason
		}
	}
	fillSelection(&result, combined)
	if len(added) > 0 {
		result.Answer = fmt.Sprintf("智能搜索 · 匹配 %d 条记录（AI 补充 %d 条）", result.DocCount, len(added))
	} else {
		result.Answer = fmt.Sprintf("智能搜索 · 匹配 %d 条记录", result.DocCount)
	}
	return result, nil
}

func fillSelection(result *Response, docs []document) {
	result.DocCount = len(docs)
	for _, d := range docs {
		result.SelectedIDs = append(result.SelectedIDs, d.refs...)
	}
}

func joinWarnings(parts ...string) string {
	var out []string
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, " ")
}

func (s *Store) bm25Search(ctx context.Context, scope, query string, intentClean bool, limit int) ([]document, error) {
	terms := queryTerms(query, scope, intentClean)
	if len(terms) == 0 {
		return nil, nil
	}
	expression := strings.Join(terms, " OR ")
	if scope == "Skills" {
		for _, group := range skillTerms {
			for _, alias := range group.han {
				if strings.Contains(query, alias) {
					expression += " OR {title tags body}: (" + group.match + ")"
					break
				}
			}
		}
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT docs.id, json_extract(docs.item,'$.title'), docs.refs
		 FROM words JOIN docs ON docs.id=words.rowid
		 WHERE words MATCH ? AND docs.scope=?
		 ORDER BY bm25(words,10,6,3), words.rowid`,
		expression, scope,
	)
	if err != nil {
		return nil, err
	}
	var docs []document
	scores := map[int64]float64{}
	lowerQuery := strings.ToLower(strings.TrimSpace(query))
	rank := 0
	err = sqlitedb.VisitRows(rows, func(r sqlitedb.Scanner) error {
		var d document
		var title, refs string
		if err := r.Scan(&d.row, &title, &refs); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(refs), &d.refs); err != nil {
			return err
		}
		d.Title = title
		score := 1 / float64(40+rank)
		if strings.EqualFold(title, lowerQuery) {
			score += 1
		} else if lowerQuery != "" && strings.Contains(strings.ToLower(title), lowerQuery) {
			score += .06
		}
		scores[d.row] = score
		docs = append(docs, d)
		rank++
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(docs, func(i, j int) bool { return scores[docs[i].row] > scores[docs[j].row] })
	if limit > 0 && len(docs) > limit {
		docs = docs[:limit]
	}
	return docs, nil
}

func (s *Store) countScopeDocs(ctx context.Context, scope string) (int, error) {
	var total int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM docs WHERE scope=?`, scope).Scan(&total)
	return total, err
}

func (s *Store) loadDocsByIDs(ctx context.Context, scope string, ids []int64, withItem bool) ([]document, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	col := "json_extract(d.item,'$.title')"
	if withItem {
		col = "d.item"
	}
	rows, err := s.db.QueryContext(ctx,
		`WITH ranked AS (SELECT value, key AS pos FROM json_each(?))
		 SELECT d.id, `+col+`, d.refs
		 FROM docs d JOIN ranked ON d.id=ranked.value
		 WHERE d.scope=?
		 ORDER BY ranked.pos`,
		string(encoded), scope,
	)
	if err != nil {
		return nil, err
	}
	return scanDocuments(rows, withItem)
}

func (s *Store) loadDocsByRefs(ctx context.Context, scope string, refs []string) ([]document, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(refs)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`WITH ranked AS (SELECT value, min(key) AS pos FROM json_each(?) GROUP BY value)
		 SELECT d.id, json_extract(d.item,'$.title'), d.refs
		 FROM docs d
		 JOIN json_each(d.refs) ref
		 JOIN ranked ON ref.value=ranked.value
		 WHERE d.scope=?
		 GROUP BY d.id
		 ORDER BY min(ranked.pos)`,
		string(encoded), scope,
	)
	if err != nil {
		return nil, err
	}
	return scanDocuments(rows, false)
}

func (s *Store) loadRemainingDocs(ctx context.Context, scope string, excluded []int64, limit int) ([]document, error) {
	var (
		query string
		args  []any
	)
	if len(excluded) == 0 {
		query = `SELECT id, item, refs FROM docs WHERE scope=? ORDER BY id LIMIT ?`
		args = []any{scope, limit}
	} else {
		encoded, err := json.Marshal(excluded)
		if err != nil {
			return nil, err
		}
		query = `SELECT id, item, refs FROM docs WHERE scope=? AND id NOT IN (SELECT value FROM json_each(?)) ORDER BY id LIMIT ?`
		args = []any{scope, string(encoded), limit}
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return scanDocuments(rows, true)
}

func scanDocuments(rows *sql.Rows, withItem bool) ([]document, error) {
	var docs []document
	err := sqlitedb.VisitRows(rows, func(r sqlitedb.Scanner) error {
		var d document
		var raw, refs string
		if err := r.Scan(&d.row, &raw, &refs); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(refs), &d.refs); err != nil {
			return err
		}
		if withItem {
			if err := json.Unmarshal([]byte(raw), &d.Item); err != nil {
				return err
			}
		} else {
			d.Title = raw
		}
		docs = append(docs, d)
		return nil
	})
	return docs, err
}

func vectorMinScore(model string) float64 {
	lower := strings.ToLower(model)
	switch {
	case strings.Contains(lower, "e5"):
		return 0.78
	case strings.Contains(lower, "bge"):
		return 0.50
	default:
		return 0.35
	}
}

// 过滤向量背景噪声，防止无关条目占满名额而阻断大模型意图补充。
func filterVectorHits(sim map[int64]float64, model string) []int64 {
	if len(sim) == 0 {
		return nil
	}
	threshold := vectorMinScore(model)
	if len(sim) >= 5 {
		var sum float64
		for _, score := range sim {
			sum += score
		}
		mean := sum / float64(len(sim))
		var variance float64
		for _, score := range sim {
			diff := score - mean
			variance += diff * diff
		}
		std := math.Sqrt(variance / float64(len(sim)))
		threshold = max(threshold, mean+0.75*std, mean+0.03)
	}
	ids := make([]int64, 0, len(sim))
	for id, score := range sim {
		if score >= threshold {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b int64) int { return cmp.Or(cmp.Compare(sim[b], sim[a]), cmp.Compare(a, b)) })
	return ids
}
