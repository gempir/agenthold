package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	defaultCatalogBaseURL = "https://skills.sh"
	defaultCatalogLimit   = 30
	maxCatalogLimit       = 100
	maxCatalogResponse    = 8 << 20
)

func (s *Service) catalogBaseURL() string {
	if u := strings.TrimRight(strings.TrimSpace(s.CatalogBaseURL), "/"); u != "" {
		return u
	}
	return defaultCatalogBaseURL
}

// BrowseCatalog queries the skills.sh leaderboard or search API.
// When query is non-empty, it searches via /api/search; otherwise it fetches
// the leaderboard tab ("all-time", "trending", or "hot") at the given 0-based page.
func (s *Service) BrowseCatalog(ctx context.Context, query, tab string, page, limit int) (CatalogPage, error) {
	query = strings.TrimSpace(query)
	if page < 0 {
		page = 0
	}
	if limit <= 0 {
		limit = defaultCatalogLimit
	}
	if limit > maxCatalogLimit {
		limit = maxCatalogLimit
	}
	if query != "" {
		return s.searchCatalog(ctx, query, limit)
	}
	switch strings.ToLower(strings.TrimSpace(tab)) {
	case "", "all-time":
		tab = "all-time"
	case "trending":
		tab = "trending"
	case "hot":
		tab = "hot"
	default:
		return CatalogPage{}, fmt.Errorf("%w: unsupported catalog tab %q (use all-time, trending, or hot)", ErrValidation, tab)
	}
	endpoint := fmt.Sprintf("%s/api/skills/%s/%d", s.catalogBaseURL(), tab, page)
	raw, err := s.fetchJSON(ctx, endpoint)
	if err != nil {
		return CatalogPage{}, err
	}
	var payload struct {
		Total   int  `json:"total"`
		HasMore bool `json:"hasMore"`
		Page    int  `json:"page"`
		Skills  []struct {
			ID                string `json:"id"`
			Source            string `json:"source"`
			SkillID           string `json:"skillId"`
			Name              string `json:"name"`
			Installs          int64  `json:"installs"`
			IsOfficial        bool   `json:"isOfficial"`
			InstallsYesterday int64  `json:"installsYesterday"`
			Change            int64  `json:"change"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return CatalogPage{}, fmt.Errorf("%w: decode skills.sh catalog response: %w", ErrUpstream, err)
	}
	items := make([]CatalogSkill, 0, len(payload.Skills))
	for _, it := range payload.Skills {
		id := it.ID
		if id == "" {
			id = strings.TrimRight(it.Source, "/") + "/" + it.SkillID
		}
		name := it.Name
		if name == "" {
			name = it.SkillID
		}
		items = append(items, CatalogSkill{
			ID:                id,
			Source:            it.Source,
			SkillID:           it.SkillID,
			Name:              name,
			Installs:          it.Installs,
			IsOfficial:        it.IsOfficial,
			InstallsYesterday: it.InstallsYesterday,
			Change:            it.Change,
			URL:               catalogSkillURL(s.catalogBaseURL(), it.Source, it.SkillID),
		})
	}
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return CatalogPage{
		Tab:     tab,
		Page:    payload.Page,
		Total:   payload.Total,
		HasMore: payload.HasMore,
		Skills:  items,
	}, nil
}

func (s *Service) searchCatalog(ctx context.Context, query string, limit int) (CatalogPage, error) {
	u, err := url.Parse(s.catalogBaseURL() + "/api/search")
	if err != nil {
		return CatalogPage{}, err
	}
	q := u.Query()
	q.Set("q", query)
	q.Set("limit", strconv.Itoa(limit))
	u.RawQuery = q.Encode()

	raw, err := s.fetchJSON(ctx, u.String())
	if err != nil {
		return CatalogPage{}, err
	}
	var payload struct {
		Query  string `json:"query"`
		Count  int    `json:"count"`
		Skills []struct {
			ID         string `json:"id"`
			Source     string `json:"source"`
			SkillID    string `json:"skillId"`
			Name       string `json:"name"`
			Installs   int64  `json:"installs"`
			IsOfficial bool   `json:"isOfficial"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return CatalogPage{}, fmt.Errorf("%w: decode skills.sh search response: %w", ErrUpstream, err)
	}
	items := make([]CatalogSkill, 0, len(payload.Skills))
	for _, it := range payload.Skills {
		id := it.ID
		if id == "" {
			id = strings.TrimRight(it.Source, "/") + "/" + it.SkillID
		}
		name := it.Name
		if name == "" {
			name = it.SkillID
		}
		items = append(items, CatalogSkill{
			ID:         id,
			Source:     it.Source,
			SkillID:    it.SkillID,
			Name:       name,
			Installs:   it.Installs,
			IsOfficial: it.IsOfficial,
			URL:        catalogSkillURL(s.catalogBaseURL(), it.Source, it.SkillID),
		})
	}
	return CatalogPage{
		Tab:     "search",
		Query:   query,
		Page:    0,
		Total:   len(items),
		HasMore: false,
		Skills:  items,
	}, nil
}

func catalogSkillURL(base, source, skillID string) string {
	source = strings.Trim(source, "/")
	skillID = strings.Trim(skillID, "/")
	if source == "" || skillID == "" {
		return base
	}
	return base + "/" + source + "/" + skillID
}

func (s *Service) fetchJSON(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "agenthold")
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: fetch %s: %w", ErrUpstream, rawURL, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogResponse+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", ErrUpstream, rawURL, err)
	}
	if len(body) > maxCatalogResponse {
		return nil, fmt.Errorf("%w: response from %s exceeded size limit", ErrUpstream, rawURL)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: %s returned HTTP %d", ErrUpstream, rawURL, resp.StatusCode)
	}
	return body, nil
}
