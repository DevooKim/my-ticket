package runner

import (
	"sync"

	"my-ticket/server/internal/ade"
)

// detectModels asks every ADE this runner offers which models it can run.
// The ADEs are asked side by side, since one of them may wait on the network.
func (r *Runner) detectModels(s *session) []ade.Catalog {
	list := make([]ade.Catalog, len(r.ADEs))
	var wg sync.WaitGroup
	for i, name := range r.ADEs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			prefix := r.Commands[name]
			if len(prefix) == 0 {
				prefix = []string{name}
			}
			// Asked with [env], so codex lists the models of the account its runs use.
			list[i] = ade.Detect(s.ctx, name, r.Env.Wrap(prefix), r.ModelExec)
			list[i].Error = r.Env.Redact(list[i].Error)
			if list[i].Error != "" {
				r.Log.Warn("detect models", "ade", name, "error", list[i].Error)
			}
		}()
	}
	wg.Wait()
	return list
}

// reportModels detects and tells the server. It runs beside the connection,
// so a slow ADE does not hold up the first message after a reconnect.
func (s *session) reportModels() {
	r := s.r
	r.detecting.Lock()
	defer r.detecting.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	s.report(Message{T: TypeModels, Models: r.detectModels(s)})
}
