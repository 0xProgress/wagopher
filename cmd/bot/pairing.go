// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"

	"github.com/0xProgress/wagopher/internal/web"
)

type pairingBridge struct {
	backend botBackend
	events  chan web.PairingEvent
}

func newPairingBridge(backend botBackend, onLinked func()) *pairingBridge {
	bridge := &pairingBridge{backend: backend, events: make(chan web.PairingEvent, 16)}
	go func() {
		defer func() {
			if recover() != nil {
				close(bridge.events)
			}
		}()
		for event := range backend.PairingEvents() {
			if event.Type == "success" && onLinked != nil {
				onLinked()
			}
			update := web.PairingEvent{Type: event.Type, Code: event.Code}
			select {
			case bridge.events <- update:
			default:
				select {
				case <-bridge.events:
				default:
				}
				select {
				case bridge.events <- update:
				default:
				}
			}
		}
	}()
	return bridge
}

func (b *pairingBridge) StartQR(ctx context.Context) error {
	return b.backend.StartQR(ctx)
}

func (b *pairingBridge) PairingEvents() <-chan web.PairingEvent {
	return b.events
}

func (b *pairingBridge) PairPhone(ctx context.Context, number string) (string, error) {
	return b.backend.PairPhone(ctx, number)
}

var _ web.PairingController = (*pairingBridge)(nil)
