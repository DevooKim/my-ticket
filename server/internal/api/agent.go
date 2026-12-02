package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

type agentBrief struct{ Body brief.Brief }

type agentLogInput struct {
	Body struct {
		Type string `json:"type" enum:"thought,action"`
		Body string `json:"body" minLength:"1"`
	}
}

type agentTextInput struct {
	Body struct {
		Body string `json:"body" minLength:"1"`
	}
}

type agentDoneInput struct {
	Body struct {
		Summary string `json:"summary" minLength:"1"`
	}
}

type agentState struct {
	Body struct {
		State string `json:"state"`
	}
}

// RegisterAgent mounts the endpoints `mt` calls from inside a run. Only a run
// token reaches them, and it acts on its own run as that run's bot.
func RegisterAgent(api huma.API, store *mtsync.Store) {
	service := mutate.New(store)
	op := func(id string) func(*huma.Operation) {
		return func(o *huma.Operation) {
			o.OperationID = id
			o.Errors = []int{403, 409}
		}
	}
	huma.Get(api, "/api/agent/context", func(ctx context.Context, _ *struct{}) (*agentBrief, error) {
		run, err := agentRun(ctx)
		if err != nil {
			return nil, err
		}
		b, err := service.AgentBrief(ctx, run)
		if err != nil {
			return nil, agentError(ctx, err)
		}
		return &agentBrief{Body: b}, nil
	}, op("agent-context"))
	huma.Post(api, "/api/agent/log", func(ctx context.Context, in *agentLogInput) (*struct{}, error) {
		run, err := agentRun(ctx)
		if err != nil {
			return nil, err
		}
		return nil, agentError(ctx, service.AgentLog(ctx, run, in.Body.Type, in.Body.Body))
	}, op("agent-log"))
	huma.Post(api, "/api/agent/ask", func(ctx context.Context, in *agentTextInput) (*struct{}, error) {
		run, err := agentRun(ctx)
		if err != nil {
			return nil, err
		}
		return nil, agentError(ctx, service.AgentAsk(ctx, run, in.Body.Body))
	}, op("agent-ask"))
	huma.Post(api, "/api/agent/done", func(ctx context.Context, in *agentDoneInput) (*agentState, error) {
		run, err := agentRun(ctx)
		if err != nil {
			return nil, err
		}
		state, err := service.AgentDone(ctx, run, in.Body.Summary)
		if err != nil {
			return nil, agentError(ctx, err)
		}
		out := &agentState{}
		out.Body.State = state
		return out, nil
	}, op("agent-done"))
	huma.Post(api, "/api/agent/fail", func(ctx context.Context, in *agentTextInput) (*struct{}, error) {
		run, err := agentRun(ctx)
		if err != nil {
			return nil, err
		}
		return nil, agentError(ctx, service.AgentFail(ctx, run, in.Body.Body))
	}, op("agent-fail"))
}

func agentRun(ctx context.Context) (string, error) {
	if run := auth.RunID(ctx); run != "" {
		return run, nil
	}
	return "", huma.Error403Forbidden("only a run token can act on a run")
}

func agentError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if mutate.IsRejected(err) {
		return huma.Error409Conflict(err.Error())
	}
	return syncError(ctx, err)
}
