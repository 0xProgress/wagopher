// SPDX-License-Identifier: AGPL-3.0-only

package wa

// PairingEvent is a bounded, client-facing update from the WhatsApp pairing flow.
type PairingEvent struct {
	Type    string
	Code    string
	Message string
}
