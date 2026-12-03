package mutate

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"my-ticket/server/internal/ade"
)

const (
	maxCatalogs = 8
	maxEfforts  = 12
)

// RunnerModels stores the models a runner found for each ADE and when it
// found them. The runner's own words are bounded here, since they reach every
// browser through sync.
func (s *Service) RunnerModels(ctx context.Context, id string, catalogs []ade.Catalog) error {
	if len(catalogs) > maxCatalogs {
		return rejected("too many ADEs")
	}
	clean := make([]ade.Catalog, 0, len(catalogs))
	for _, c := range catalogs {
		if !slices.Contains(ade.Names(), c.ADE) {
			continue
		}
		if len(c.Efforts) > maxEfforts {
			c.Efforts = c.Efforts[:maxEfforts]
		}
		if c.Models == nil {
			c.Models = []ade.Model{}
		}
		if c.Efforts == nil {
			c.Efforts = []string{}
		}
		if len(c.Error) > 300 {
			c.Error = c.Error[:300]
		}
		clean = append(clean, c)
	}
	data, err := json.Marshal(clean)
	if err != nil {
		return fmt.Errorf("encode runner models: %w", err)
	}
	if len(data) > 256<<10 {
		return rejected("model list too large")
	}
	return s.runWrite(ctx, func(m *mutation) error {
		if err := m.update("runners", id, map[string]any{"models": string(data), "models_at": m.now}); err != nil {
			return err
		}
		return m.record("runners", id, "put")
	})
}
