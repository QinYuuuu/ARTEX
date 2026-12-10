package siderequest

import (
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestNewRequiresInitializedRuntime(t *testing.T) {
	for _, cfg := range []*config.Config{nil, {}, {RuntimeID: "uninitialized-constructor-test"}} {
		requests, err := New(cfg)
		require.Nil(t, requests)
		require.Error(t, err)
	}
}
