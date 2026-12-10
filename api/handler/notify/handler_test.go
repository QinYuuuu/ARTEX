package notify

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestCreateProtocol(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		offline    bool
		status     int
	}{
		{"invalid", "{", false, 400}, {"empty", "", false, 400}, {"offline before decode", "{", true, 503},
		{"zero values and trailing JSON", `{"name":"test","enabled":false,"rate_per_min":0,"filter":{}} {}`, false, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mocks.NewMockNotify(t)
			h := &Handler{notify: c}
			var readyErr error
			if tc.offline {
				readyErr = apperrors.New(apperrors.Unavailable, "offline")
			}
			c.EXPECT().Ready(mock.Anything).Return(readyErr).Once()
			if tc.status == 200 {
				c.EXPECT().CreateChannel(mock.Anything, mock.MatchedBy(func(in dto.NotifyChannelInput) bool {
					return in.Name != nil && *in.Name == "test" && in.Enabled != nil && !*in.Enabled && in.RatePerMin != nil && *in.RatePerMin == 0 && in.Filter != nil && in.Kind == nil
				})).Return(int64(9), nil).Once()
			}
			w := httptest.NewRecorder()
			h.CreateChannel(w, httptest.NewRequest("POST", "/", strings.NewReader(tc.body)))
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			if tc.status == 200 {
				require.JSONEq(t, `{"id":9}`, w.Body.String())
			}
			if tc.name == "empty" {
				require.JSONEq(t, `{"error":"请求体不是合法 JSON: EOF"}`, w.Body.String())
			}
		})
	}
}

func TestUpdateLookupBeforeDecode(t *testing.T) {
	for _, tc := range []struct {
		name, id, body string
		lookup         error
		status         int
	}{
		{"bad id", "bad", "{", nil, 400}, {"overflow", "999999999999999999999", "{", nil, 400},
		{"missing before malformed body", "7", "{", apperrors.New(apperrors.NotFound, "通知渠道不存在"), 404},
		{"database error before body", "7", "{", errors.New("read failed"), 500},
		{"malformed", "7", "{", nil, 400}, {"negative accepted", "-1", `{}`, nil, 200}, {"zero accepted", "0", `{}`, nil, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mocks.NewMockNotify(t)
			h := &Handler{notify: c}
			c.EXPECT().Ready(mock.Anything).Return(nil).Once()
			id := int64(7)
			if tc.id == "-1" {
				id = -1
			}
			if tc.id == "0" {
				id = 0
			}
			if tc.name != "bad id" && tc.name != "overflow" {
				c.EXPECT().CheckChannel(mock.Anything, id).Return(tc.lookup).Once()
			}
			if tc.status == 200 {
				c.EXPECT().UpdateChannel(mock.Anything, id, dto.NotifyChannelInput{}).Return(id, nil).Once()
			}
			r := httptest.NewRequest("PATCH", "/", strings.NewReader(tc.body))
			r.SetPathValue("id", tc.id)
			w := httptest.NewRecorder()
			h.UpdateChannel(w, r)
			require.Equal(t, tc.status, w.Code)
			if tc.lookup != nil {
				require.Contains(t, w.Body.String(), tc.lookup.Error())
			}
		})
	}
}

func TestDeliveryQueryAndResponse(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  dto.NotifyDeliveryQuery
	}{
		{"?channel_id=bad&page=-1&page_size=oops", dto.NotifyDeliveryQuery{Page: 1, PageSize: 50}},
		{"?channel_id=-7&page=2&page_size=999&state=failed&event_kind=finding_created", dto.NotifyDeliveryQuery{ChannelID: -7, Page: 2, PageSize: 999, State: "failed", EventKind: "finding_created"}},
		{"?channel_id=999999999999999999999", dto.NotifyDeliveryQuery{Page: 1, PageSize: 50}},
	} {
		c := mocks.NewMockNotify(t)
		h := &Handler{notify: c}
		c.EXPECT().Ready(mock.Anything).Return(nil).Once()
		c.EXPECT().ListDeliveries(mock.Anything, tc.want).Return(dto.NotifyDeliveryPage{Deliveries: []dto.NotifyDelivery{{FindingID: 9007199254740993}}, Page: tc.want.Page, PageSize: tc.want.PageSize}, nil).Once()
		w := httptest.NewRecorder()
		h.ListDeliveries(w, httptest.NewRequest("GET", "/"+tc.query, nil))
		require.Equal(t, 200, w.Code)
		require.Contains(t, w.Body.String(), `"finding_id":"9007199254740993"`)
		require.NotContains(t, w.Body.String(), `"batch_id"`)
		require.NotContains(t, w.Body.String(), `"sent_at"`)
	}
}

func TestErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{apperrors.New(apperrors.Invalid, "invalid"), 400}, {apperrors.New(apperrors.NotFound, "missing"), 404},
		{apperrors.New(apperrors.Unavailable, "offline"), 503}, {apperrors.New(apperrors.Upstream, "rejected"), 502}, {errors.New("storage"), 500},
	} {
		c := mocks.NewMockNotify(t)
		h := &Handler{notify: c}
		c.EXPECT().Ready(mock.Anything).Return(nil).Once()
		c.EXPECT().TestChannel(mock.Anything, int64(7)).Return(dto.NotifyTestResult{}, tc.err).Once()
		r := httptest.NewRequest("POST", "/", nil)
		r.SetPathValue("id", "7")
		w := httptest.NewRecorder()
		h.TestChannel(w, r)
		require.Equal(t, tc.status, w.Code)
		require.Contains(t, w.Body.String(), tc.err.Error())
	}
}

func TestSuccessEnvelopes(t *testing.T) {
	c := mocks.NewMockNotify(t)
	h := &Handler{notify: c}
	c.EXPECT().ListChannels(mock.Anything).Return([]dto.NotifyChannel{}, nil).Once()
	w := httptest.NewRecorder()
	h.ListChannels(w, httptest.NewRequest("GET", "/", nil))
	require.JSONEq(t, `{"channels":[]}`, w.Body.String())
	for i, fn := range []http.HandlerFunc{h.DeleteChannel, h.RetryDelivery} {
		c.EXPECT().Ready(mock.Anything).Return(nil).Once()
		r := httptest.NewRequest("POST", "/", nil)
		r.SetPathValue("id", "7")
		// Each operation returns the same legacy success envelope.
		if i == 0 {
			c.EXPECT().DeleteChannel(mock.Anything, int64(7)).Return(nil).Once()
		} else {
			c.EXPECT().RetryDelivery(mock.Anything, int64(7)).Return(nil).Once()
		}
		w := httptest.NewRecorder()
		fn(w, r)
		require.JSONEq(t, `{"ok":true}`, w.Body.String())
	}
}
