package mcp

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/builder/mcpclient"
	"github.com/Autumn-27/artex/common/dto"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/stretchr/testify/require"
)

type sessionClient struct {
	err    error
	closes int
}

func (c *sessionClient) Tools(context.Context) ([]actool.CoreTool, error) { return nil, c.err }
func (c *sessionClient) Close() error                                     { c.closes++; return nil }

type sessionFactory map[int64]*sessionClient

func (f sessionFactory) Connect(_ context.Context, server dto.MCPServer) (mcpclient.Client, error) {
	if c := f[server.ID]; c != nil {
		return c, nil
	}
	return nil, errors.New("connection failed")
}

func (f sessionFactory) ConnectScopeSentry(context.Context, dto.MCPServer) (mcpclient.ScopeSentryClient, error) {
	return nil, errors.New("unexpected ScopeSentry connection")
}

func TestSessionRetainsAndClosesEveryOpenedClient(t *testing.T) {
	failed := &sessionClient{err: errors.New("tools/list failed")}
	ready := &sessionClient{}
	session := open(t.Context(), []dto.MCPServer{{ID: 1, Name: "offline"}, {ID: 2, Name: "failed"}, {ID: 3, Name: "ready"}}, sessionFactory{2: failed, 3: ready})
	require.Len(t, session.Servers(), 1)
	require.EqualValues(t, 3, session.Servers()[0].ID)
	require.Zero(t, failed.closes)
	require.Zero(t, ready.closes)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(session.Close)
	}
	wg.Wait()
	session.Close()
	require.Equal(t, 1, failed.closes)
	require.Equal(t, 1, ready.closes)
}
