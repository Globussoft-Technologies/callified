package dial

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolvedTataAccountRequiresGrant(t *testing.T) {
	for _, provider := range []string{"tata", "smartflo", "tata_tele"} {
		t.Run(provider, func(t *testing.T) {
			for _, tc := range []struct {
				allowed   bool
				lookupErr error
				denied    bool
			}{{false, nil, true}, {false, errors.New("lookup failed"), true}, {true, nil, false}} {
				calls := 0
				err := authorizeResolvedTataAccount(context.Background(), provider, 42, 9, 3, func(_ context.Context, account, org, user int64) (bool, error) {
					calls++
					require.EqualValues(t, 42, account)
					require.EqualValues(t, 9, org)
					require.EqualValues(t, 3, user)
					return tc.allowed, tc.lookupErr
				})
				require.Equal(t, 1, calls)
				if tc.denied {
					require.ErrorContains(t, err, "not assigned")
				} else {
					require.NoError(t, err)
				}
			}
		})
	}
}
func TestResolvedTataAccountWithoutIdentityFailsClosed(t *testing.T) {
	called := false
	lookup := func(context.Context, int64, int64, int64) (bool, error) { called = true; return true, nil }
	require.Error(t, authorizeResolvedTataAccount(context.Background(), "tata", 0, 9, 3, lookup))
	require.False(t, called)
	require.NoError(t, authorizeResolvedTataAccount(context.Background(), "tata", 42, 9, 0, lookup))
	require.NoError(t, authorizeResolvedTataAccount(context.Background(), "exotel", 42, 9, 3, lookup))
	require.False(t, called)
}
