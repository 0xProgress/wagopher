# Security policy

Use the latest release when possible. Wagopher is an unofficial WhatsApp
personal-account client; do not expose its dashboard to an untrusted network.
The default bind address is loopback. A reverse proxy or private tunnel should
provide HTTPS when remote access is needed. Panel deployments may use plain
HTTP unless the panel operator configures TLS.

Report suspected vulnerabilities through GitHub's private vulnerability
reporting for this repository. Include the affected version, impact, and
reproduction details, but exclude real phone numbers, message bodies, session
data, and authentication tokens. Do not open a public issue for an unpatched
security vulnerability.

Wagopher stores WhatsApp session data, settings, and (when enabled) bounded
message/media cache data in its data directory. Treat backups and diagnostic
bundles as sensitive, even though bundles omit credentials and message bodies.
