package api

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"

	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/push"
)

type pushKey struct {
	Body struct {
		Enabled   bool   `json:"enabled"`
		PublicKey string `json:"public_key"`
	}
}

type pushSubscribeInput struct {
	Body struct {
		Endpoint string `json:"endpoint" minLength:"1" maxLength:"2048"`
		P256dh   string `json:"p256dh" minLength:"1" maxLength:"256"`
		Auth     string `json:"auth" minLength:"1" maxLength:"256"`
	}
}

// pushEndpointInput carries the endpoint in a body: it is a capability URL
// that must stay out of request logs and paths.
type pushEndpointInput struct {
	Body struct {
		Endpoint string `json:"endpoint" minLength:"1" maxLength:"2048"`
	}
}

type pushStatus struct {
	Body struct {
		Subscribed bool `json:"subscribed"`
	}
}

// RegisterPush mounts the web push endpoints. Responses never carry the
// stored endpoint or keys. Only a person reaches them, never a bot's token:
// a bot must not be able to point the person's notifications somewhere else.
// Each account has its own subscriptions (SPEC §6.1).
func RegisterPush(api huma.API, service *push.Service) {
	person := func(ctx context.Context) error {
		forbidden := huma.Error403Forbidden("only the person can manage push")
		if auth.RunID(ctx) != "" {
			return forbidden
		}
		// The schema dump builds these routes with no service.
		if service == nil {
			return nil
		}
		actor := auth.ActorID(ctx)
		human, err := service.IsPerson(ctx, actor)
		if err != nil {
			return syncError(ctx, err)
		}
		if !human || actor != auth.AccountID(ctx) {
			return forbidden
		}
		return nil
	}
	enabled := func() error {
		if !service.Enabled() {
			return huma.Error409Conflict("push is not set up on this server")
		}
		return nil
	}
	op := func(id string) func(*huma.Operation) {
		return func(o *huma.Operation) { o.OperationID = id }
	}
	huma.Get(api, "/api/push", func(ctx context.Context, _ *struct{}) (*pushKey, error) {
		if err := person(ctx); err != nil {
			return nil, err
		}
		out := &pushKey{}
		out.Body.Enabled = service.Enabled()
		out.Body.PublicKey = service.PublicKey()
		return out, nil
	}, op("get-push"))
	huma.Post(api, "/api/push/subscribe", func(ctx context.Context, in *pushSubscribeInput) (*struct{}, error) {
		if err := person(ctx); err != nil {
			return nil, err
		}
		if err := enabled(); err != nil {
			return nil, err
		}
		err := service.Save(ctx, auth.AccountID(ctx), push.Subscription{Endpoint: in.Body.Endpoint, P256dh: in.Body.P256dh, Auth: in.Body.Auth})
		if errors.Is(err, push.ErrInvalid) {
			return nil, huma.Error400BadRequest("invalid push subscription")
		}
		if err != nil {
			return nil, syncError(ctx, err)
		}
		return nil, nil
	}, func(o *huma.Operation) {
		o.OperationID = "push-subscribe"
		o.DefaultStatus = 204
		o.Errors = []int{403, 409}
	})
	huma.Post(api, "/api/push/unsubscribe", func(ctx context.Context, in *pushEndpointInput) (*struct{}, error) {
		if err := person(ctx); err != nil {
			return nil, err
		}
		if err := service.Remove(ctx, auth.AccountID(ctx), in.Body.Endpoint); err != nil {
			return nil, syncError(ctx, err)
		}
		return nil, nil
	}, func(o *huma.Operation) {
		o.OperationID = "push-unsubscribe"
		o.DefaultStatus = 204
		o.Errors = []int{403}
	})
	huma.Post(api, "/api/push/status", func(ctx context.Context, in *pushEndpointInput) (*pushStatus, error) {
		if err := person(ctx); err != nil {
			return nil, err
		}
		found, err := service.Has(ctx, auth.AccountID(ctx), in.Body.Endpoint)
		if err != nil {
			return nil, syncError(ctx, err)
		}
		out := &pushStatus{}
		out.Body.Subscribed = found
		return out, nil
	}, func(o *huma.Operation) { o.OperationID = "push-status"; o.Errors = []int{403} })
}
