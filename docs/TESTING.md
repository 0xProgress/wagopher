# Testing

Automated checks:

```sh
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test ./...
```

## Real-phone release checklist

Use a secondary WhatsApp account as the sender. Review the risk notice before
linking the bot's personal account. Mark each case only after testing on the
target release.

| Test | Private chat | Group |
|---|---:|---:|
| Delete text, image, video, voice note, and sticker | ☐ | ☐ |
| Edit text twice and verify both versions | ☐ | ☐ |
| View-once photo/video in react mode | ☐ | ☐ |
| View-once photo/video in auto mode | ☐ | ☐ |
| Disabled or out-of-scope feature does not cache or forward | ☐ | ☐ |
| Message cached before restart is handled after restart | ☐ | ☐ |
| Message sent while bot was offline is not incorrectly forwarded | ☐ | ☐ |
| Away reply sends once, respects schedule and cooldown | ☐ | n/a |
| `/getpp`, `/sticker`, `/toimg`, `/save`, and `/dl` | ☐ | ☐ |
| `/qr`, `/time`, `/currency`, `/calc`, `/remind` across restart | ☐ | ☐ |
| Dashboard setup, OTP login, settings, reconnect, and logout | ☐ | n/a |
| Console remains quiet on common failures | ☐ | ☐ |

Also test each privacy scope (`all`, `private`, `groups`, `chats`) and verify
defaults leave caching, forwarding, and auto-replies off. A real phone is
required to validate whatsmeow event shapes, pairing, message delivery, and
WhatsApp account behavior; fake-backend tests cannot establish those facts.
