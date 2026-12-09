# Agent Master Prompt: build the whole bot without stopping

Put this file at `docs/AGENT-MASTER-PROMPT.md`. It is a single prompt for an autonomous coding agent (GitHub Copilot agent mode, or the Copilot coding agent). It contains everything the agent needs to build the bot end to end, make its own decisions, checkpoint its progress, and keep going.

---

## A. How to run it so it doesn't keep pausing

Agents stop for three reasons: they **ask you questions**, the tool **asks permission** for each action, or a **request limit** is hit. Each has a fix.

| Cause | Fix |
|---|---|
| Agent asks questions | The prompt below has an *autonomy contract*: decide, log in `docs/DECISIONS.md`, continue. All the open questions are already answered in the docs. |
| Tool approvals | In VS Code, enable auto-approval for agent tools (search settings for "auto approve", e.g. `chat.tools.global.autoApprove`; names differ by version). **Only do this in a dev container, VM, or a throwaway folder**, because it lets the agent run any terminal command without asking. |
| "Continue to iterate?" request limit | Raise the agent request limit (search settings for "agent max requests", e.g. `chat.agent.maxRequests`). |
| Context fills up and quality drops | The prompt makes the agent keep `docs/PROGRESS.md` up to date and commit after every phase. If a session ends or drifts, open a **new chat and paste the same prompt**; it reads `PROGRESS.md` and resumes exactly where it stopped. |

**Option 1: VS Code agent mode (recommended).** You watch it work and can intervene. Paste the prompt in a fresh chat.

**Option 2: Copilot coding agent (asynchronous).** Create a GitHub issue containing the prompt and assign it to Copilot; it works in the background and opens a pull request. Add a `.github/workflows/copilot-setup-steps.yml` that installs Go, ffmpeg, and Node (for UI screenshots) so its environment matches. Check that its network allowlist permits Go module downloads. It can't test with a real phone, so expect to review the PR and run the phone tests yourself.

**Honest expectation:** a single unattended run will produce a project that compiles, passes its own tests, and has a working dashboard in fake-WhatsApp mode. But whatsmeow event shapes and real WhatsApp behaviour can only be confirmed on a real phone, so plan on a fix-and-retest pass for antidelete, antiedit, and antiviewonce. The prompt makes the agent capture real event samples to make that pass fast.

---

## B. Fill in these values (or leave the defaults)

```
PROJECT_NAME = wabot
GO_MODULE    = github.com/0xProgress/wabot
```

---

## C. THE PROMPT: copy everything from here down

---

# Mission

Build **PROJECT_NAME**, a lightweight, open-source (AGPL-3.0) WhatsApp personal-account bot in Go using whatsmeow, with an embedded web dashboard, **completely, from an empty repository to a finished, documented, tested project, in one continuous run**.

Read these first; they are the specification:

- `.github/copilot-instructions.md` (hard rules; always in force)
- `docs/WhatsApp-Bot-Build-Guide.md` (features, architecture, schemas, phases)
- `docs/Planning-Costs-and-Risks.md` (budgets, reliability, security, Pterodactyl)
- `docs/Copilot-Build-Playbook.md` (phase tasks, web UI spec, API contract, test matrix)

Where this prompt and those documents differ, **this prompt wins** (it is the latest). Where documents disagree with each other, follow the most specific one and log the discrepancy.

# Autonomy contract (read twice)

1. **Do not ask me questions. Do not wait for confirmation. Do not stop between phases.** I'm not watching.
2. When something is ambiguous, choose the documented default, or the safest simple option, write one line in `docs/DECISIONS.md` (decision + reason), and continue.
3. **Never present a plan and stop.** Plan briefly (a task list is fine), then execute.
4. Work phase by phase in the order below, but treat the whole list as one job. When a phase passes its gate, commit and immediately start the next.
5. **When you hit an error:** read it, fix it, re-run. You have up to **3 genuinely different attempts** per problem. If still blocked, record it in `docs/BLOCKERS.md` (what you tried, error text, suggested manual step), stub nothing, **skip to the next independent task**, and come back at the end.
6. The only reasons to stop completely: the filesystem/tools are unavailable, or every remaining task is blocked. Then write the final report anyway.
7. Do not rewrite or delete the spec documents. You may *append* clarifications to `docs/DECISIONS.md`.
8. No `TODO`, no placeholder code, no fake data in finished code. If something truly can't be completed, it goes in `BLOCKERS.md`, not in the code as a stub.

# Checkpoint protocol (so you can resume after any interruption)

- Maintain `docs/PROGRESS.md`: a checklist of every phase and sub-task with status (`todo`, `doing`, `done`, `blocked`), the last command run, and the exact next step.
- **At the very start:** if `docs/PROGRESS.md` exists, read it and resume from the first non-`done` item. Do not redo finished work. If it doesn't exist, create it.
- Update it and `git commit` after **every** phase (and after any large sub-task). Commit messages: `phase N: <summary>`.
- Keep a task list visible while working and keep it in sync with `PROGRESS.md`.

# Quality gates (every phase, before moving on)

1. `go build ./...` succeeds with `CGO_ENABLED=0`.
2. `go vet ./...` clean; `gofmt` clean.
3. `go test ./...` passes; `go test -race` on packages with concurrency (cache, wa, web).
4. A smoke run: start the binary in fake-WhatsApp mode (below), hit the relevant surface, confirm it behaves, confirm the console is quiet.
5. The phase's acceptance checks from the Playbook (the fake-testable parts).
6. Self-review the diff against the Definition of Done in the instructions file; fix violations.

# How you test without a phone: the fake WhatsApp backend

Build a **fake backend** early (Phase 2) so everything can be verified end to end:

- A `Messenger` interface (see instructions) with a whatsmeow implementation **and** a fake implementation.
- A `devfake` **build tag** (and `--dev-fake` flag, only compiled in with the tag; **never in release builds**) that runs the whole app against the fake: simulated pairing (QR/code appear, then "link succeeds" after a call to a dev endpoint), simulated owner number, and a **dev-only API** to inject events: incoming text/image/video/voice/sticker, view-once messages, revokes, edits, reactions, and to read back what the bot "sent".
- Use it for: feature tests, the OTP login flow (the fake records the code the bot "sends"), and **end-to-end UI tests** (Playwright if you can install it; otherwise `httptest` + HTML assertions). Take screenshots of every dashboard page at 360px and 1280px, light and dark, and check them against the UI spec.

# Capture real event samples (for my later fix pass)

When running with `--debug` on a real connection, write **redacted** protobuf-as-JSON samples of these events to `data/debug/events.jsonl` (bounded to about 2 MB, rotating, never message text, never phone numbers, JIDs hashed): message revoke, message edit, view-once wrappers, reactions, unknown/unhandled message types, media download failures. Add a dashboard "Download debug bundle" that includes them. This lets me paste real shapes back to you if a feature misbehaves on a real phone.

# Authentication: WhatsApp-code login (replaces the "admin password" in the docs)

The dashboard is for the **instance owner**. Login works like this:

**Authorised numbers:** the linked account's own number is always authorised. The owner may add extra numbers in the Account page (default: none).

**Normal login (WhatsApp is linked and connected)**
1. Login page asks for a phone number (normalise digits; same parser as `getpp`; configurable default country code).
2. `POST /api/auth/request-code`: **always returns the same generic response** ("If this number is authorised, a code has been sent to its WhatsApp") with similar timing, whether or not the number is authorised (no number enumeration). Only if authorised, generate the code and send it via the `Messenger` (for the owner's own number this lands in their self-chat). Skip these self-sent messages in the cache/away/command handlers so they never trigger anything.
3. Code format: **8 digits**, from `crypto/rand`, valid **5 minutes**, **single use**. Message text: `Your <PROJECT_NAME> dashboard login code: 12345678 (valid 5 minutes). If this wasn't you, ignore this message.`
4. Store only a salted hash of the code, in memory (it's fine to lose pending codes on restart). Compare in constant time.
5. `POST /api/auth/verify` with number + code. **Limits:** max 5 wrong attempts per code (then the code is invalidated), max 3 code requests per number per 15 minutes, max 10 requests per hour globally, plus per-IP limits; show a clear countdown on lockout. Code sends go through the shared send rate limiter.
6. On success: create a session: 256-bit random token, store only its hash server-side, cookie `HttpOnly; SameSite=Strict` (add `Secure` when served over HTTPS or `X-Forwarded-Proto: https`), **7-day sliding expiry** (optional "remember this device" for 30 days), CSRF token returned for mutating requests. Provide logout and "sign out everywhere".
7. The Login UI has two steps (number, then code), a resend button with cooldown, and friendly errors. Code input: numeric keypad on mobile, `autocomplete="one-time-code"`.

**First-run / not-linked bootstrap (no WhatsApp yet, so no code can be sent)**
- On first run, and whenever the account is logged out, generate a random **setup token** (24+ chars) and print **once** to the console as a ready-to-click URL: `http://<host>:<port>/setup?token=...`. Also allow overriding via env `SETUP_TOKEN`. Persist it hashed in `data/`; invalidate it as soon as pairing succeeds.
- While not linked, the dashboard serves **only** the Setup wizard, and only to a browser that presents a valid setup token (then it gets a short-lived setup session). Nothing else is reachable.
- Setup wizard: risk note, then link WhatsApp via **QR (live over SSE)** or **pair code (enter number, show the code)**, then pick features (all off by default), then a "you're in" screen that signs the owner in (the owner just proved possession of the setup token and linked their own number).

**Lockout recovery (WhatsApp disconnected, so codes can't be delivered)**
- The bot reads simple **console (stdin) commands**: `login-code` prints a one-time 8-digit code valid 10 minutes that logs in without WhatsApp; `setup-token` prints a fresh setup token; `help` lists them. (On a Pterodactyl panel the console input is the process's stdin, so this works there.) Also provide the same as CLI subcommands: `botname login-code`, `botname setup-token`.
- Never accept any recovery path over the network without a code or token that was shown only on the console.

**Global rules:** bind address configurable (`127.0.0.1` default on a PC; `0.0.0.0` on panels); warn in the README that panels typically serve plain HTTP; security headers (CSP without inline script where practical, `X-Frame-Options`, `Referrer-Policy`, `X-Content-Type-Options`); all mutating routes require the CSRF token; never log codes, tokens, or message content.

# Build order (run all of it)

Do Phases 0 to 12 exactly as specified in the Playbook, with these additions and overrides:

**Milestone A: foundation (Phases 0 to 4)**
- Phase 0 repo bootstrap, Makefile, CI, SPDX headers, `.gitignore`.
- Phase 1 config (YAML + env + flags), slog logging, whatsmeow connect/pair, graceful shutdown, stdin console commands skeleton.
- Phase 2 `Messenger` interface + whatsmeow impl **+ fake backend with `devfake` tag and dev event-injection API**, event router, command registry, `ping`/`menu`/`help`.
- Phase 3 store, migrations, settings, `inScope()`, `/settings`.
- Phase 4 message cache, bounded media pipeline, janitor.

**Milestone B: features (Phases 5 to 8)**
- Phase 5 antidelete + antiedit. Phase 6 antiviewonce. Phase 7 away message. Phase 8 all utilities (`time`, `qr`, `currency`, `getpp`, `sticker`, `toimg`, `calc`, `remind`, `save`, `status`, `ghost`, `dl`).
- Each feature must have fake-backend end-to-end tests (inject message, inject revoke, assert forward).

**Milestone C: dashboard (Phases 9 and 10)**
- Phase 9 web API **with the WhatsApp-code auth above** (not password auth), SSE, CSRF, rate limits, stats, logs ring buffer, chats list, debug bundle.
- Phase 10 the full UI per Playbook section 6, **except the Login and Setup screens follow the auth section above**. Pages: Login, Setup wizard, Overview, Privacy, Utility, Commands, Logs, Account (authorised numbers, sessions, re-pair, log out). Verify with screenshots at 360px and 1280px in both themes; fix visual defects you find.

**Milestone D: ship (Phases 11 and 12)**
- Phase 11 `doctor`, tool detection with graceful degradation, Dockerfile, Pterodactyl install script + egg variables (`RECOVERY`-style variables replace `ADMIN_PASSWORD`: use `SETUP_TOKEN` optional, `AUTO_UPDATE_TOOLS`, `GOMEMLIMIT`, `LOG_LEVEL`), release workflow, README, CONTRIBUTING, SECURITY, issue templates, `docs/TESTING.md`.
- Phase 12 hardening: walk the pre-release checklist in `Planning-Costs-and-Risks.md`, `govulncheck`, lint, pprof behind `--debug`, a short fake-backend soak test (e.g. 10 minutes of synthetic load) recording RSS and goroutine counts into `docs/PERFORMANCE.md` (note clearly that real 24h soak must be run by the owner).

# Things you decide yourself (don't ask)

Library choices within the rules (QR library, YAML parser, expression evaluator, password/hash helpers); the accent colour and icon set; log wording; table/column names beyond what's specified; retries/backoff values; default numbers (caps, TTLs) where the docs give a range. Record non-obvious choices in `docs/DECISIONS.md`.

# Never do

- Never copy code from Knightbot-MD or any other bot. Re-implement from behaviour.
- Never use CGO, a shell string for subprocesses, external CDNs, or unbounded buffers.
- Never log message bodies, codes, tokens, or full phone numbers at INFO or above.
- Never ship the `devfake` build in release artifacts.
- Never commit secrets, `data/`, or `*.db`.

# Final deliverables

1. The complete repository, committed on the default branch, building cleanly.
2. `docs/PROGRESS.md` fully updated; `docs/DECISIONS.md`; `docs/BLOCKERS.md` (if any).
3. `docs/REPORT.md`: what was built; what was verified (and how); **exactly what must be tested on a real phone** with the commands to run; known risks and limitations; how to run in dev, with Docker, and on Pterodactyl.
4. A closing message with a 10-line summary and the single command to start the bot.

# Begin now

Check for `docs/PROGRESS.md`. Resume or start at Phase 0. Do not reply with a plan and stop; start executing.
