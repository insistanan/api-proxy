package search

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSearchAdvancedParametersBuild(t *testing.T) {
	t.Run("tavily search and readDepth", func(t *testing.T) {
		q := Query{
			Operation:      "search",
			Query:          "llm benchmark",
			Limit:          5,
			Depth:          "advanced",
			Topic:          "news",
			TimeRange:      "week",
			Domains:        []string{"arxiv.org"},
			ExcludeDomains: []string{"spam.example"},
		}
		require.NoError(t, q.Validate("tavily", "", 20, 8000))
		op, err := q.Build("tavily", "")
		require.NoError(t, err)
		require.Equal(t, "advanced", op.Body["search_depth"])
		require.Equal(t, "news", op.Body["topic"])
		require.Equal(t, "week", op.Body["time_range"])
		require.Equal(t, []string{"arxiv.org"}, op.Body["include_domains"])
		require.Equal(t, []string{"spam.example"}, op.Body["exclude_domains"])

		rq := Query{Operation: "read", URL: "https://example.org/doc", Format: "markdown", ReadDepth: "advanced"}
		require.NoError(t, rq.Validate("tavily", "", 20, 8000))
		rop, err := rq.Build("tavily", "")
		require.NoError(t, err)
		require.Equal(t, "advanced", rop.Body["extract_depth"])
	})

	t.Run("exa depth topic excludeDomains timeRange", func(t *testing.T) {
		q := Query{
			Operation:      "search",
			Query:          "transformer scaling",
			Limit:          5,
			Depth:          "deep",
			Topic:          "research",
			TimeRange:      "month",
			ExcludeDomains: []string{"medium.com"},
		}
		require.NoError(t, q.Validate("exa", "", 20, 8000))
		op, err := q.Build("exa", "")
		require.NoError(t, err)
		require.Equal(t, "deep", op.Body["type"])
		require.Equal(t, "research paper", op.Body["category"])
		require.Equal(t, []string{"medium.com"}, op.Body["excludeDomains"])
		require.NotEmpty(t, op.Body["startPublishedDate"])
	})

	t.Run("brave and searxng operators and freshness", func(t *testing.T) {
		bq := Query{
			Operation:      "search",
			Query:          "go generics",
			Limit:          5,
			Language:       "en",
			TimeRange:      "month",
			Domains:        []string{"go.dev"},
			ExcludeDomains: []string{"w3schools.com"},
		}
		require.NoError(t, bq.Validate("brave", "", 20, 8000))
		bop, err := bq.Build("brave", "")
		require.NoError(t, err)
		require.Equal(t, "pm", bop.Params["freshness"])
		require.Equal(t, "go generics site:go.dev -site:w3schools.com", bop.Params["q"])

		sq := Query{
			Operation: "search",
			Query:     "rust async",
			Limit:     5,
			Topic:     "code",
			TimeRange: "year",
		}
		require.NoError(t, sq.Validate("searxng", "", 20, 8000))
		sop, err := sq.Build("searxng", "")
		require.NoError(t, err)
		require.Equal(t, "it", sop.Params["categories"])
		require.Equal(t, "year", sop.Params["time_range"])
	})

	t.Run("rejects conflicting timeRange and from/to", func(t *testing.T) {
		q := Query{Operation: "search", Query: "test", TimeRange: "week", From: "2026-01-01"}
		require.Error(t, q.Validate("tavily", "", 20, 8000))
	})

	t.Run("rejects unsupported readDepth on exa", func(t *testing.T) {
		rq := Query{Operation: "read", URL: "https://example.org", ReadDepth: "advanced"}
		require.Error(t, rq.Validate("exa", "", 20, 8000))
	})
}
