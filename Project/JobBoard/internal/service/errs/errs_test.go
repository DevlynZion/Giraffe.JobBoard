package errs

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

var sentinels = []*Error{
	ErrNotFound, ErrAlreadyClaimed, ErrBlocked, ErrConflict, ErrNoWork, ErrNotEnrolled,
	ErrIdentityNotResolved, ErrRateLimited, ErrForbidden, ErrInvalidInput, ErrTooLarge,
	ErrPossibleSecret, ErrTakenOver, ErrStale, ErrAtRisk, ErrAccountDisabled, ErrStepUpRequired,
	ErrMaintenance, ErrClientTooOld, ErrSchemaTooNew, ErrReviewNotEnabled, ErrClaimLimit, ErrInternal,
	ErrGitHubUnavailable,
}

func TestEverySentinelHasATableCode(t *testing.T) {
	seen := map[contract.Code]bool{}
	for _, s := range sentinels {
		if _, ok := contract.Lookup(s.ContractCode()); !ok {
			t.Errorf("%q maps to code %q missing from the contract table", s, s.ContractCode())
		}
		if seen[s.ContractCode()] {
			t.Errorf("code %q has two sentinels", s.ContractCode())
		}
		seen[s.ContractCode()] = true
	}
}

func TestEveryServerCodeHasASentinel(t *testing.T) {
	have := map[contract.Code]bool{}
	for _, s := range sentinels {
		have[s.ContractCode()] = true
	}
	for _, e := range contract.Table() {
		if e.Code == contract.OK || e.Source == contract.SourceClient {
			continue
		}
		if !have[e.Code] {
			t.Errorf("server code %q has no sentinel", e.Code)
		}
	}
}

func TestCodeOfSentinels(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want contract.Code
	}{
		{"bare sentinel", ErrAlreadyClaimed, contract.AlreadyClaimed},
		{"wrapped once", fmt.Errorf("claim ticket 7: %w", ErrBlocked), contract.Blocked},
		{"wrapped twice", fmt.Errorf("api: %w", fmt.Errorf("service: %w", ErrNotEnrolled)), contract.NotEnrolled},
		{"with details", With(ErrRateLimited, Details{RetryAfter: 3 * time.Second}), contract.RateLimited},
		{"wrapped with details", fmt.Errorf("claim: %w", With(ErrAlreadyClaimed, Details{Holder: "ada"})), contract.AlreadyClaimed},
		{"plain error", errors.New("disk full"), contract.Internal},
		{"wrapped plain error", fmt.Errorf("store: %w", errors.New("disk full")), contract.Internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := contract.CodeOf(tt.err); got != tt.want {
				t.Errorf("CodeOf = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDetailedErrorMatchesItsSentinel(t *testing.T) {
	err := fmt.Errorf("claim: %w", With(ErrAlreadyClaimed, Details{Holder: "ada"}))
	if !errors.Is(err, ErrAlreadyClaimed) {
		t.Fatalf("errors.Is(err, ErrAlreadyClaimed) = false")
	}
	if errors.Is(err, ErrBlocked) {
		t.Fatalf("errors.Is(err, ErrBlocked) = true")
	}
}

func TestDetailsOf(t *testing.T) {
	err := fmt.Errorf("claim: %w", With(ErrBlocked, Details{Blockers: []int64{3, 5}}))
	d, ok := DetailsOf(err)
	if !ok {
		t.Fatalf("DetailsOf found no details")
	}
	if len(d.Blockers) != 2 || d.Blockers[0] != 3 || d.Blockers[1] != 5 {
		t.Errorf("Blockers = %v, want [3 5]", d.Blockers)
	}
	if _, ok := DetailsOf(ErrBlocked); ok {
		t.Errorf("DetailsOf(bare sentinel) found details")
	}
	if _, ok := DetailsOf(errors.New("x")); ok {
		t.Errorf("DetailsOf(plain error) found details")
	}
}

func TestDetailedErrorMessage(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"no details", With(ErrConflict, Details{}), "conflict"},
		{"holder", With(ErrAlreadyClaimed, Details{Holder: "ada"}), "already claimed: held by ada"},
		{"holder and since", With(ErrAlreadyClaimed, Details{Holder: "ada", Since: time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)}), "already claimed: held by ada; since 2026-12-21T09:00:00Z"},
		{"blockers", With(ErrBlocked, Details{Blockers: []int64{3, 5}}), "blocked by open dependencies: blockers #3, #5"},
		{"retry after", With(ErrRateLimited, Details{RetryAfter: 2 * time.Second}), "rate limited: retry after 2s"},
		{"field and reason", With(ErrInvalidInput, Details{Field: "title", Reason: "must not be empty"}), "invalid input: field title; must not be empty"},
		{"warning", With(ErrConflict, Details{Holder: "ada", Warning: "Take over anyway?"}), "conflict: held by ada; Take over anyway?"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.want {
				t.Errorf("Error() = %q, want %q", got, tt.want)
			}
		})
	}
}
