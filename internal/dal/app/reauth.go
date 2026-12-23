package app

import (
	"context"
	"sync/atomic"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
)

type servedKey struct{}

type servedCredential struct {
	provider   string
	credential auth.Credential
}

func (c *credentials) authorize(ctx context.Context) (context.Context, func(context.Context) bool) {
	var last atomic.Pointer[servedCredential]
	ctx = context.WithValue(c.pool.Asked(ctx), servedKey{}, &last)
	return ctx, func(attempt context.Context) bool { return c.refreshServed(attempt, last.Load()) }
}

func noteServed(ctx context.Context, provider string, credential auth.Credential) {
	if last, ok := ctx.Value(servedKey{}).(*atomic.Pointer[servedCredential]); ok {
		last.Store(&servedCredential{provider: provider, credential: credential})
	}
}

func (c *credentials) refreshServed(ctx context.Context, served *servedCredential) bool {
	if served == nil || served.credential.Type != "oauth" || served.credential.Refresh == "" {
		return false
	}
	if _, err := c.pool.RefreshRejected(ctx, served.provider, served.credential); err != nil {
		c.log.Warn("app: credential refresh after a rejected request failed", "provider", served.provider, "grantEnded", pool.IsDefinitiveRefreshError(err))
		return false
	}
	return true
}
