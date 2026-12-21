package auth

import "context"

type Kind string

const (
	KindHuman Kind = "human"
	KindAgent Kind = "agent"
)

type Scope string

const (
	ScopeFull    Scope = "full"
	ScopeNoAdmin Scope = "no_admin"
)

type Principal struct {
	AccountID int64
	Kind      Kind
	Name      string
	TokenID   int64
	SessionID int64
	Scope     Scope
}

func (p Principal) CanAdminister() bool {
	return p.Kind == KindHuman && p.Scope == ScopeFull
}

type principalKey struct{}

func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok && p.AccountID != 0
}
