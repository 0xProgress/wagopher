// SPDX-License-Identifier: AGPL-3.0-only

package features

import (
	"context"
	"testing"

	"github.com/0xProgress/wagopher/internal/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type statusSettings struct {
	value string
}

func (s *statusSettings) GetSetting(context.Context, string, string) (string, bool, error) {
	return s.value, true, nil
}
func (*statusSettings) SetSetting(context.Context, string, string, string) error { return nil }
func (s *statusSettings) AllSettings(context.Context, string) (map[string]string, error) {
	return map[string]string{"status_auto_view": s.value}, nil
}
func (*statusSettings) EnsureDefaults(context.Context, string) error { return nil }
func (*statusSettings) Close() error                                 { return nil }

type statusReadRecorder struct {
	calls int
}

func (r *statusReadRecorder) MarkStatusRead(context.Context, *events.Message) error {
	r.calls++
	return nil
}

var _ store.Store = (*statusSettings)(nil)

func TestStatusHandlerOnlyReadsIncomingStatusesWhenEnabled(t *testing.T) {
	settings := &statusSettings{value: "off"}
	messenger := &statusReadRecorder{}
	handler := NewStatusHandler("owner", settings, messenger, quietLogger())
	status := &events.Message{Info: types.MessageInfo{
		MessageSource: types.MessageSource{Chat: types.StatusBroadcastJID},
		ID:            "status-1",
	}}
	handler.HandleEvent(status)
	if messenger.calls != 0 {
		t.Fatal("status marked read while disabled")
	}
	settings.value = "on"
	handler.HandleEvent(status)
	if messenger.calls != 1 {
		t.Fatalf("status read calls = %d, want 1", messenger.calls)
	}
	status.Info.IsFromMe = true
	handler.HandleEvent(status)
	if messenger.calls != 1 {
		t.Fatal("own status was marked read")
	}
}
