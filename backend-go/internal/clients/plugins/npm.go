package plugins

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

func (s *Service) searchNPM(ctx context.Context, listing *Listing, keyword, query string, offset int) error {
	query = strings.TrimSpace(query)
	if len(query) > 256 || offset < 0 || offset > 100000 {
		return fmt.Errorf("npm 搜索最多 256 字节，分页偏移需在 0–100000 范围内")
	}
	var result struct {
		Objects []struct {
			Package struct{ Name, Version, Description string }
		}
		Total *int
	}
	address := "https://registry.npmjs.org/-/v1/search?text=" + url.QueryEscape(strings.TrimSpace("keywords:"+keyword+" "+query)) + fmt.Sprintf("&size=250&from=%d", offset)
	if err := s.fetch(ctx, address, &result); err != nil {
		return err
	}
	if result.Total == nil || *result.Total < 0 || len(result.Objects) > 250 {
		return fmt.Errorf("npm 搜索响应缺少有效总数或超出分页上限")
	}
	listing.Discovery = &Discovery{Query: query, Offset: offset, Total: *result.Total}
	for _, object := range result.Objects {
		pkg := object.Package
		if !npmName.MatchString(pkg.Name) || !exactVersion.MatchString(pkg.Version) {
			return fmt.Errorf("npm 目录含无效包名或版本")
		}
		listing.Available = append(listing.Available, Entry{ID: "npm:" + pkg.Name + "@" + pkg.Version, Name: pkg.Name, Version: pkg.Version, Description: pkg.Description, Marketplace: "npm", Installable: true, Target: "npm:" + pkg.Name + "@" + pkg.Version})
	}
	return nil
}
