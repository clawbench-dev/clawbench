[English](README.en.md) | [中文](README.md)

# ClawBench — AI Workbench, United Across Devices

<p align="center">
  <img src="docs/screenshots/product_hero.en.png" alt="ClawBench" width="960">
</p>

**From Palm to Desktop** — An AI workbench for every screen.

> 🏠 **Homepage**: [https://clawbench.pages.dev/](https://clawbench.pages.dev/)

Brings the full power of AI agents to every screen — phone, tablet, and desktop. File browsing, code editing, AI conversation, Git operations, tasks, one app does it all, whether you're on the go or at your desk.

Core Advantage: Native passthrough of AI capabilities (tool calls, extended thinking, Skills, MCP) with zero adaptation cost, fully preserving the power of these agents. ClawBench is a complete workbench on every platform — files, code, Git, AI, tasks, TTS — with mobile interactions carefully crafted for one-handed use and full desktop support for serious work.

- **Supported Platforms**: Browser (PC / Tablet / Phone), Android App, PWA, HarmonyOS (experimental)
- **AI Agents**: ClawBench Agent (built in, no external CLI required), CodeBuddy, Claude Code, OpenCode, Codex, Qoder CLI (international / China editions), Doubao, DeepSeek Harness, MiMo-Code, Pi, Kimi, Antigravity, Grok Build, ZCode, Cursor, Hermes Agent, Command Code, OpenClaw

📖 **User Guide** (Chinese): [ClawBench User Guide](docs/user-guide/README.md) · [online edition with sidebar](https://clawbench.pages.dev/docs/)

<p align="center">
  <img src="assets/architecture.en.svg" alt="ClawBench Deployment Architecture" width="640">
</p>

---

## Quick Start

An experimental native HarmonyOS client is available for development. See the [HarmonyOS client notes](harmony/README.md) for build instructions, verified capabilities and remaining work. It is not yet a supported release platform.

### Prerequisites

- **A PC (Linux / macOS / Windows) or an Android phone with [Termux](docs/user-guide/TERMUX.md)**: To run the ClawBench server, with at least one AI agent CLI installed (CodeBuddy, Claude Code, OpenCode, Codex, Qoder CLI, Doubao, MiMo-Code, Pi, or Kimi)
- **Any device**: Install the [ClawBench Android App](https://github.com/xulongzhe/clawbench/releases), or open the server address in any browser — desktop, tablet, or phone

### One-line Installer (Node.js included)

Don't want to set up Node.js yourself? One command:

```bash
# Linux / macOS
curl -fsSL https://clawbench.pages.dev/install.sh | bash
```

```powershell
# Windows (PowerShell)
irm https://clawbench.pages.dev/install.ps1 | iex
```

> **Nothing happening for a long time on Windows?** `irm` has no timeout of its own, so when the network is blocked it hangs on downloading the script itself with a completely silent window. Save it with a timeout first and run it — it then fails with an error instead of waiting forever:
> ```powershell
> irm https://clawbench.pages.dev/install.ps1 -OutFile install.ps1 -TimeoutSec 60
> .\install.ps1
> ```

The script does two things: makes sure Node.js is available (reuses an existing 20+ install, otherwise downloads one), then installs ClawBench with npm.

- No admin rights, nothing written outside your home: Linux / macOS install to `~/.local/share/clawbench`, Windows to `%LOCALAPPDATA%\clawbench`
- Inside mainland China it uses the npmmirror CDN for both Node.js and npm, and falls back to the official sources when the mirror is unreachable
- Run `clawbench` afterwards and open `http://localhost:20000`; the random password is printed on first start
- **AI agents are not installed here.** Open the web UI — the welcome screen is a **wide grid** (filter by all / installed / installable, plus search) where every agent has an "Install" button that installs it on this machine, also through the China mirror; Settings › Agents has an "Installable" group as well

**Versions and verification.** The script installs the **latest** version, so two runs may install different builds — it is not a reproducible install. Pin it explicitly when you need that; the version actually installed is printed at the end:

```bash
# Linux / macOS: pin the version
curl -fsSL https://clawbench.pages.dev/install.sh | CLAWBENCH_VERSION=0.130.0 bash
```

```powershell
# Windows: pin the version (no way to pass arguments through `irm | iex`)
$env:CLAWBENCH_VERSION = '0.130.0'; irm https://clawbench.pages.dev/install.ps1 | iex
```

To pin the script itself, save it first and verify it (the sha256 is published in the [release notes](https://github.com/clawbench-dev/clawbench/releases) for the matching tag):

```bash
curl -fsSL https://clawbench.pages.dev/install.sh -o install.sh
echo "<sha256>  install.sh" | sha256sum -c - && bash install.sh
```

The npm package itself is covered by npm's `dist.integrity` check; the script does not re-implement that.

**Uninstall:**

```bash
# Linux / macOS
curl -fsSL https://clawbench.pages.dev/install.sh | bash -s -- --uninstall
```

```powershell
# Windows: save it first, then run
irm https://clawbench.pages.dev/install.ps1 -OutFile install.ps1
.\install.ps1 -Uninstall
```

Uninstalling only removes the three things the script wrote (the install directory, the PATH marker in your rc file / user PATH). **Your data is left alone** — sessions, config and the `.clawbench` data directory stay where they are.

### npm Install

If Node.js is already set up, you can do it yourself:

```bash
npm install -g @xulongzhe/clawbench
# Start
clawbench
```

Supports Linux (x64/arm64), macOS (Intel/Apple Silicon), and Windows (x64). npm automatically selects the correct platform-specific binary package.

### Download & Start

Download the latest ZIP package from [GitHub Releases](https://github.com/xulongzhe/clawbench/releases), extract and you're ready:

```bash
# Asset names carry the version, so resolve the latest tag before building the URL
TAG=$(curl -sI https://github.com/xulongzhe/clawbench/releases/latest \
  | grep -i '^location:' | sed 's|.*/tag/||' | tr -d '\r\n')
wget "https://github.com/xulongzhe/clawbench/releases/download/${TAG}/clawbench-linux-amd64-${TAG}.zip"
unzip "clawbench-linux-amd64-${TAG}.zip"
cd clawbench
./clawbench
```

### Docker Deployment

```bash
docker pull ghcr.io/clawbench-dev/clawbench:latest
docker run -d --restart unless-stopped -p 20000:20000 -v clawbench-data:/data ghcr.io/clawbench-dev/clawbench:latest
```

Customize the host port with `-p` (e.g., `-p 20300:20000`). The `clawbench-data` volume persists all data.

> `--restart unless-stopped` (or `always`) is required for in-app upgrades: the container replaces its own binary and exits with code 0, and Docker's restart policy brings the new version back up. Do **not** use `--restart on-failure` — a graceful shutdown exits 0, so it never triggers and the container stays stopped. The recommended upgrade path is still `docker pull` + recreate the container, since rebuilding from an unchanged image reverts the in-place replacement.

To view the auto-generated password:

```bash
docker exec $(docker ps -qf ancestor=ghcr.io/clawbench-dev/clawbench) cat /data/.clawbench/auto-password
```

> A random 32-character hex password (128-bit entropy) is auto-generated on first startup and printed to the console in a bordered box. Save it securely.

Once deployed, access `http://server-ip:20000` from your phone app or any browser:

- **Android App**: Native integration, auto-connect, full feature support
- **Mobile / Desktop Browser**: **Chrome** recommended on mobile — supports installing as a PWA app (Add to Home Screen) for a near-native experience

### 📱 Run Completely on an Android Phone (Termux)

> See the full guide in **[Termux (Android)](docs/user-guide/TERMUX.md)**.

ClawBench runs completely on your Android phone inside [Termux](https://f-droid.org/repo/com.termux.app.apk). The pure-Go `linux-arm64` backend, the built-in web frontend, and your AI agents all run locally on the phone — no separate PC or server required:

```bash
pkg install -y nodejs-lts git
npm install -g @xulongzhe/clawbench
clawbench
```

> 📡 **Public Access**: To access ClawBench from the public internet (commuting, traveling, etc.), see the **[Public Access Guide](docs/user-guide/PUBLIC_ACCESS.md)**  — supports IPv6 direct connection and EasyTier decentralized networking (no VPS required).

---

## Core Features

> The table below is a feature overview. **Per-feature instructions, screenshots, and edge cases live in the [ClawBench User Guide](docs/user-guide/README.md) (Chinese).**

| Module | Highlights |
|---|---|
| 📁 **File Management** | Recursive browsing (120+ extensions), search & sort, list/grid views, multi-select batch ops, upload & directory-tree download, **name-clash choice (overwrite / keep both)**, **automatic retry on flaky networks** (backoff for uploads, Range-resumed downloads), drag-and-drop move, paste upload, **untitled-buffer new file** (named on first save), `.gitignore`-aware dimming, **favorites for folders/files** (toolbar dialog + per-row star, also reachable from the empty state), **inspect-element in HTML previews** (quote a page element into the chat with its selector, size, text and HTML), **preview translation** (Markdown / text / CSV / HTML into any supported UI language, one click back to the original), **text encoding selection and auto-detection** (switch UTF-8 / GBK and more when a preview looks garbled), **file share links** (revocable capability tokens; in-page relative-link navigation in the share page), **interactive OpenAPI/Swagger preview** |
| 🎨 **Code Preview & Editing** | CodeMirror browse/edit dual mode, **syntax highlighting for 170+ languages** (across the editor and the preview renderer; long-tail grammars lazy-load, so the first screen does not pay for them), autocompletion (11 languages), **Sticky Scroll**, VS Code-style search bar, diff flash highlighting, **Excalidraw canvas** (`.xdraw` / `.excalidraw`), **draw.io diagrams** (`.drawio`, embedded editor with save, export to PNG / SVG / XML into the project or the device), **HTML render preview** (sandboxed iframe, shared by the quick-preview pane and the viewer; find-in-page and quote-on-selection work inside it; the source behind HTML/OpenAPI previews is editable in place), path jumps with line ranges |
| 📝 **Markdown** | Render/source toggle, TOC drawer, LaTeX, Mermaid, **inline zoom** (click a diagram on desktop to zoom in place — cursor-anchored wheel zoom and drag-to-pan, no fullscreen detour), image lightbox, **code-link preview overlay**, **self-contained HTML export** (KaTeX fonts inlined) |
| 📄 **Documents & Media** | Native Word / Excel / PowerPoint rendering, paged PDF with zoom, **one table control everywhere** — every table switches between **simple and data view**; data view adds global search, header sorting, per-column filters, column statistics, hide/freeze columns, data bars and totals (any all-numeric column past the first makes it the default). CSV / TSV open as a table with the source file still editable, and chat / Markdown-preview tables use the same control, inline image/audio/video players, lightbox, **quote text from a PDF into the chat** and in-document search (Ctrl+F) |
| 🤖 **AI Agents** | **AI harnesses** are managed as their own page (scan / install / add manually, model snapshot and capability bits), while an agent keeps only its persona and preferences and points at a harness; **25 agents** (ClawBench Agent (built in), CodeBuddy, Claude Code, OpenCode, Codex, Qoder / Qoder CN, Doubao, DeepSeek Harness, MiMo, Pi, Kimi, Antigravity, Grok Build, ZCode, Cursor, Hermes Agent, Command Code, OpenClaw, Qwen Code, Cline, GitHub Copilot, MiniMax Code, Kiro, TRAE), **built-in agent with zero dependencies** (in-process tool loop; three permission modes, thinking depth, tool budgets configured per harness on the harness detail page, a toggle for reaching files outside the project, **adjustable context compaction** (auto-compact switch / reserve tokens / recent tokens kept), and the same context usage / output-rate reporting as ACP backends; **sub-agents** — hand a self-contained survey to a fresh-context sub-agent and get back just its report, with a per-agent count cap; **delegation models** — each agent can list models with a usage condition (plus a thinking-depth choice), and the main model picks one for a sub-task by that condition; sub-tasks can also request read-only / write-only permission, never wider than the parent), **one-click install** (welcome grid and Settings page, China mirror by default), **custom ACP agents** (any tool that speaks ACP over stdio — give it a spawn command, no backend adapter needed), streaming responses, visible reasoning, **sub-agent content grouping**, **multi-agent team panel** (CodeBuddy Agent Teams: member roster with status icons, tool counts and token usage; member output auto-grouped and grouped by member name when the parent card is missing; member badge on permission cards), **custom avatars** (40 DiceBear styles grouped by people / robots / shapes / patterns; changing the seed re-renders every tile; or **upload your own image** — cropped to a square in the browser, validated on the server; generated avatars share a soft tinted background), **drag-to-reorder** (order applies globally), thinking-depth levels (**per session only** — changing one session never affects others; switching models re-derives the level for the new model instead of carrying the previous one over), persisted model choice, **tap-to-switch model** (Hermes goes through `session/set_model`), **model rate / pricing** (credit-billed agents show their own relative rate first and fall back to the per-million-token USD price; approximations carry `~`), persisted ACP context state, **session/task counts + disable toggle + delete guard** (a disabled agent is hidden from every creation entry; existing sessions are unaffected), **"current project only" scope** (an agent visible in just one project), **cross-agent skill discovery** (a Skill installed by any agent is visible to all agents, including **project-local `.agents/skills`**, with git-source sync and deduplication; auto-injection is a per-agent whitelist, nothing injected by default), **MCP servers** (configure once globally and every ACP agent can use them; per agent you choose all / none / a subset, each entry has a **Test** button that performs a real handshake, **on-demand tool loading** — the built-in agent gives the model only each tool's name and one-line purpose by default and loads full parameters through `tool_search`, remembered per session, so many tools never flood the context, the AI can do the setup in conversation via its built-in MCP tools, and you can **import by pasting JSON** — the `mcpServers` block from Claude Desktop / Code / Cursor is recognised, including a bare service table or a single service object), **add from a market** (the MCP, Skills and App settings pages can discover and install from a market — the official MCP registry and skills.sh are built in, and you can point them at your company's own sources; before installing you see what process will run, what gets written and which capabilities are asked for, and installed entries are checked for updates by origin) |
| 💬 **AI Conversation** | Tool-call visualization, **interactive question cards**, suggested replies, slash commands (ACP + built-in merged, including **`/btw` side questions** — answered by the built-in agent from a session snapshot without occupying the current agent), **unified quote cards** (selection / file / issue / pipeline / message share one form; notes editable, jump back to source; commenting on what you are reading **delivers straight to the active session**, cross-session quoting moved to a **long-press** on the quote bar, and the expanded bar shows a persistent "send to <session>" row to retarget), **external links rendered as selectable text** (long-press to copy; a tap shows the full URL and asks before leaving the app), message queue, **mid-turn interjection** (fold a message into the reply being generated; merge-only backends like Claude/Codex mark it "merged into previous reply"), disconnect protection, **auto-continue on abnormal termination**, **reports back when a background task finishes** (CodeBuddy opens its own turn when a background command ends; the reply is persisted and pushed like any other), **unattended mode** (a per-session orthogonal switch: the AI keeps pushing the task forward until it confirms completion, instead of handing the floor back after one reply), **context panel** (token breakdown plus the **last turn's output rate**, measured over the time the model was actually emitting text; the message details dialog shows that turn's rate too), rewind & fork, auto-summary, RAG result cards, draft restore, completion popup, **copy messages / code blocks / tables as images** (rendered exactly as seen on screen, with a logo + product-name footer) |
| 👥 **AI Group Chat** | **Multi-agent collaboration/debate**: bring several agents (across backends) into one group. **Host mode** — a host decides who speaks next and gives the instruction; members speak in turn sharing context and a summary is produced at the end; **Free mode** — no host, members relay via **@-mentions**, and can @ you to hand the floor back. **Unattended mode** (an orthogonal switch) — when on, the loop no longer hands the floor back; members keep working until they confirm the task is done (host decides alone / free mode confirms by majority), with an "Unattended" chip in the session info bar. **The same agent can be added multiple times (instances)** — each instance gets its own name (from the name pool) and avatar, and discloses the **real agent name**; members have **independent persistent connections** (reusing resume/idle reclamation), **incremental injection** (only what's new since a member last spoke), **@-mention cards** (the card itself is the public call-out, its note is the BCC), **user name** (how members address you; kept distinct from agent names both ways), **BCC** (visible to one member only), **parallel speaking** (simultaneously, without seeing each other), **member panel** (collapsible above the composer: avatars of whoever is speaking now plus round progress; expanded, each member gets a status pill, real agent name and model, context usage, tap to jump to their latest reply, and ordinary members can be stopped individually), **per-member context usage & single-member compaction** (usage lives in the member panel only — tap it to open that member's context page; compact one member without disturbing the group timeline), member add/remove system events, in-group attachments & quotes, **tap a speaker's avatar to open that agent's config**, human interruption anytime (queued as "interject"), `/cb-*` commands run by the host |
| 📂 **Session Management** | Create / switch / archive / **delete** sessions (irreversible; purged after the retention window), **footer sort menu** (recent activity / created / manual, plus a "hide empty sessions" toggle, off by default, remembered per device), **move to another project** (the session takes its messages, usage and tags along; a group chat moves as a whole, and is refused outright when one of its members' agents is unavailable in the target project), **global session view** (switch 「本项目 / 全局」 in the list footer to list all non-archived sessions from every project with scroll paging, **grouped by project by default** — current project first, the rest by recent activity, with a toggle back to a flat list; each row carries a project tag, and the full row menu — pin, rename, tags, move, share, archive, delete — works across projects; clicking jumps straight to that project and session), **session tags** (project-scoped, hash-colored), **AI auto-naming** (title generated by the helper model after the first message; shares one implementation with manual "generate title"), unread counted **per item**, per-project session restore, swipe-to-switch toggle, **session sharing** (a public read-only link to the selected messages; the body is assembled live, so the link never grows with the conversation while summaries, renames and avatars stay current; in-page TOC, gap markers, machine-readable discovery metadata, managed per project), **Share Center** (a left-dock tab listing every public file / folder / session / meeting link of this project, with copy, open, share to another app, send by mail and revoke) |
| 🗂️ **Project Management** | Project registry (**Settings → Project** lists every project: session count, last-active, directory status, repo kind), one-tap switch, **change path** (point a project at its directory's new location after a move/rename — all history follows, nothing on disk is touched), **delete project data** (clears all of that project's sessions / messages / tasks / tags / shares / RAG index without touching the directory on disk; a project whose directory is gone only needs a second confirmation), project identity as an integer id (renaming/moving a directory is a single UPDATE) |
| 🧭 **Workflows** | A left-dock tab: draw a multi-step task as a node graph on a canvas (each node is an **agent step**, added with 「+」, with undo / redo), with edges chosen by success / failure / always and a **plain-language condition prompt**, supporting branches, loop limits and default edges; **interactive / unattended** run modes (scheduled runs default to unattended), per-node **allow questions** (on by default, multi-turn) and **ask before handoff** (off by default, waits for 「Submit to next step」), with steps handed off by an AI-written **handoff card**; **one run is one chat session** and each node execution gets its own session, live progress is a chronological timeline, plus pause / resume / cancel and a read-only snapshot for past runs; three templates (blank / maker + reviewer / parallel review), workflow-level auto-approve, run limits (Settings → Workflow); run manually or from **scheduled tasks**, **hosted apps can ship read-only workflows**, and the AI can create or edit workflows with built-in MCP tools |
| 📋 **Todos** | A left-dock Todos tab for things to handle later (title, Markdown notes, optional due date), kept per project with a scope capsule that switches an item to **global** (visible from every project); open / done segments, highlighted search, due reminders (notification center and system notifications); drag or quote an item into a chat, and the AI can list / add / update / delete them through built-in MCP tools (delete asks for confirmation); can be turned off in Settings |
| ⏰ **Task Scheduling** | Cron schedules (presets + custom), **event triggers** (`issue.opened` / `pr.merged` / `pipeline_done`), **mail triggers** (a mailbox plus gates on sender / subject / body / has-attachment) and **webhook triggers** (POST to a generated URL, request body prepended to the prompt, token rotatable), **execution target can be an agent or a workflow** (each workflow run creates a new run session), optional **pre-AI script** (cron only; a silent exit 0 skips the AI run and sends no notification), just ask in chat to create a task (the AI calls its built-in task tools), 3-level breadcrumb navigation, **"Stop" button while running** (halts every running execution of the task in one tap), continue-chat from run details, completion push |
| 🔗 **Git & Software Forge** | Commit history, **branch graph**, diff view, working-tree changes, three-tab management (worktree/branches/tags), swipe-to-delete; **fetch from remote** (updates remote refs only — never the branch or working tree) with **ahead/behind, unpushed-commit and new-remote-commit markers**; **Software Forge** (GitHub, GitLab and Gitea / Forgejo, self-hosted included — Activity/Issues/Merges/Pipelines tabs, "mine" filters, **issue and comment translation**, event-driven tasks, quote to chat, per-host credential isolation) |
| 💻 **Web Terminal** | PTY + xterm.js, multi-session multi-tab, **three-mode gesture system**, virtual key toolbar, key/symbol config, quick commands, **open current directory** (tracks live `cd`), **drag-and-drop upload into the shell's cwd**, **16 terminal themes** (curated, with live palette preview; terminal tabs are restored after switching projects or reloading), mobile input drawer; **SSH tabs**: connect to any host (the server acts as the SSH client, password or private key), connections can be saved, tested and imported from `~/.ssh/config`, and the host key fingerprint is remembered on first connect and must be confirmed if it ever changes, with an optional **egress through a bridge port mapping**; **serial tabs** (pick an enabled serial mapping) and a **server list** entry (recent connections and quick actions) |
| 📊 **Statistics** | Usage overview (donut with cache-hit drilldown, including **AI working time** — total wall-clock time across model calls and tool execution, auto-scaled from milliseconds to days), dimension filters and chart switching, **code inventory** (gocloc per-language snapshot), **code churn** (per-author time trend); the header also carries a **usage capsule** (cycle budget vs a linear baseline, on a **fixed-day or calendar-month** cycle; you can narrow it to a chosen set of agents sharing one quota; one alert when you run ahead and one when it is exhausted — advisory only, never blocking) |
| 🔊 **Speech** | **TTS**: 6 server engines (Edge / OpenAI-compatible / Alibaba Bailian / Tencent Cloud / Volcano Engine / MiniMax) plus the **phone's own speech engine** (per-device, never silently falls back to the server), summary backend simple / api / **auto (content-based routing)**, long replies are **synthesised segment by segment and start playing early**, and a failed summary falls back to the full text instead of the last thousand characters, group chat read aloud per speaker in turn; **STT**: streaming and non-streaming modes, an OpenAI-compatible endpoint (e.g. vLLM Whisper), Doubao Seed-ASR, Alibaba Bailian and Tencent Cloud ASR; **voice input works in any text field** (writes at the caret; with no caret it opens a bottom capsule); **continuous conversation** (mic stays open, sends on a trigger word or a pause, reopens after the answer is read aloud, and you can interrupt by speaking; **the status strip shows how much speech this session has used so far**); **one-shot voice WebSockets for embedded devices** (recognise → generate → read aloud, or generate → read aloud, streaming PCM over a single connection that stays open for many turns) |
| 📹 **Meetings** | A left-dock tab where every meeting leaves a **permanent record**: desktop app, Android app and desktop browsers can host, and a **token link** lets anonymous viewers watch in a browser without signing in; **P2P WebRTC by default** (the server only relays SDP/ICE — no new port, 8-viewer cap, no TURN), or switch on the **relay service** (a separately deployed LiveKit: the host uploads once, no viewer cap, works across networks); **there is no meeting type** — screen (full display / window), camera and microphone are device cards you can swap mid-call without renegotiation; two-layer speaking permission, member screen sharing (HTTPS required), Windows hosts can be remote-controlled by viewers (pointer + keyboard); in relay mode **muting someone or turning off speaking never cuts chat** (the control channel is independent of the speaking permission, so late joiners still see earlier chat); **the annotation canvas carries its own "save keyframe / record" buttons** (the full-screen canvas covers the bottom action bar, so capture or start recording right there); **AI notes** record each channel separately (speaker labels are just each person's display name) → a project-doc-assisted **revised transcript** → minutes, and all three artifacts can be **regenerated individually** (transcript regeneration re-runs speech recognition); **keyframe snapshots** are captured automatically and slotted into the transcript timeline, and a **record** button turns the shared picture (with annotations burned in) plus the meeting mix into video segments listed under the record's resources; artifacts kept forever under `.clawbench/notes/` (the whole recording merged into one file, transcript as WebVTT, plus timelines for files opened during the meeting, who was sharing, and what was on screen); records can be renamed, and meeting events land in the notification center |
| 📧 **Mail** | A built-in mail client (left dock tab): multiple IMAP + SMTP accounts, message list and reader (sandboxed HTML, remote images loaded by default with a per-device switch to block them, attachment download), compose / reply / forward, local drafts, unread badges, **mark all as read**, **body translation** (into any supported UI language, one click back to the original, HTML layout and images kept intact, translations cached); **width-adaptive** — drill-down on narrow panels, list and reader side by side on wide ones; incremental fetch every 3 minutes, **new-mail alerts** (new unread inbox mail is merged into one entry for the notification center, system notifications and IM push; historical mail is not replayed when an account is first connected), and **mail can trigger tasks** (sender / subject / body / has attachment); a server-side master switch turns the whole feature off, and alerts have their own mute-only switch |
| 🔌 **Model Providers** | Register a self-hosted or third-party endpoint once as a reusable "endpoint + credential" and reference it from agents and the helper model; **authoritative model catalog** (models.dev) plus provider-declared model lists and brand icons, **per-model manual context window** (falls back to the endpoint-reported value, then the catalog; an unknown window means no auto-compaction), with a **real connectivity test per model**; keys are write-only and never echoed back, but can be revealed on demand; **own-service accounts** for CodeBuddy / Cursor / Command Code / Antigravity, each with its own panel: no endpoint, no auth mode, no model list — just that backend's own account token, shareable across agents; a credential remembers which backend it belongs to and binding it to the wrong one is rejected on save; CodeBuddy additionally offers a **service edition** (dedicated / private deployments take an enterprise domain) |
| 🔀 **SSH Tunnel** | Transparent for all protocols (HTTP/HTTPS/WS/SSE/gRPC), **bidirectional port mapping** (forward ssh -L + reverse ssh -R), **transport chosen server-side** (SSH on its own port / HTTP/2 on the main port, h2 by default, every client follows), arbitrary target hosts, automatic port allocation, health check & reconnect, one-tap localhost URL; **bridges**: the server host and native clients register automatically, standalone bridges pair with a code (downloadable for five platforms) and can probe ports, scan the LAN, and carry forward / reverse and serial mappings for the server |
| 🧩 **App Center** | Apps are **data dropped in**, not features compiled into the program: put an app directory under `apps/` in the data directory and it appears in the left dock without upgrading the binary. Two forms (with a backend / page only), **custom icon**, capability whitelist (ask / notify / share / script / scheduled task / chat inject), open-to-start, start-stop with idle reclamation; managed from the App Center tab, with a per-app switch for whether it shows in the left dock; a **frontend JS SDK** (npm) can be imported standalone, and an app backend is just a plain HTTP service (standard library is enough — no separate backend SDK) |
| 🎨 **Themes** | **36 named themes**, live system-follow, **circular-reveal theme-switch animation** (expands from the top-right button to fill the screen), **custom wallpaper** (local gallery / Bing daily / **animated styles**; opacity/blur, per-device selection), custom fonts, **stepless UI scaling** (50%–200% in 1% steps; the whole UI — icons and terminal font included — scales off the root font size), quick theme picker |
| 📱 **Multi-Device** | Android App (native bridge, **floating status window**, **Live Updates / Dynamic Island**, self-update, **protocol-number compatibility gate**, full i18n), installable PWA, full local run on a phone via Termux |
| 🌐 **Built-in Browser** | A left-dock "Browser" tab in the desktop client and the Android app: multiple tabs (up to 8), address bar with search, reload/stop, in-page find, context menu; **the AI drives it through 24 built-in MCP `browser_*` tools** (open, click, type, press, scroll, hover, select, wait, answer dialogs, manage tabs, screenshot, run a script inside the page with `browser_evaluate`; on desktop also read the current site's cookies including HttpOnly ones, and the network requests' status / headers / response body), with the target element briefly highlighted; **several devices can keep browser tabs open at once without taking over from each other** — the AI lists them with `browser_clients` and picks the target for the session with `browser_use_client`; when more than one is online and none was chosen it asks rather than guessing (lists the devices so the AI can pick one or ask the user with a question card); the target device is asked to open a tab only when it has none; Android keeps working while the browser page is in the background; **port mappings for loopback addresses (`127.0.0.1` / `localhost`)**: clicking a localhost link in chat auto-creates an "auto" mapping, and opening one in the built-in browser reuses an existing mapping or opens the original address and offers a dismissible banner to create one (auto mappings are reclaimed after 30 idle minutes); AI browser navigation never auto-creates a mapping |
| 🖥️ **Desktop Client** | Electron shell hosting the same Web UI; **frameless window on Windows / Linux** (minimize/maximize/close drawn in the header; macOS keeps its native traffic lights); native system notifications (click to open session/task/repo, **still delivered while minimized**), native context menu, external links to default browser, **self-signed certificates remembered per host + fingerprint** (clearable in settings), **SSH port mapping** (keepalive + auto-reconnect), multi-server management (safeStorage-encrypted credentials, **per-server passwords**), **resolution-based auto UI scaling** (Ctrl+wheel / Ctrl+=/-/0 native zoom), **self-update** (side-by-side install + pointer switch, rollback-capable; full package with SHA256 verification; GitHub mirrors in CN), `Ctrl+Shift+R` hard refresh / `F12` DevTools |
| 🔔 **Notifications** | **Notification center** (a left-dock tab that gathers session / task / repo / usage / **meeting** / **new-mail** events into a traceable log, filtered by project/type/time through one shared capsule control; deliberately separate from the badges), sound + haptics, desktop system notifications, task-completion push, **DingTalk / Feishu / WeChat bot push** (browse sessions and send messages from IM) |
| 🔑 **Credentials** | Settings › System › Credentials stores API keys and database passwords encrypted (write-only: there is no reveal button); the AI only sees each entry's name and purpose, writes `$NAME`, and ClawBench substitutes the real value at execution time and scrubs it from the output before returning it to the model — same for the built-in agent and third-party CLIs (via the built-in MCP server); when something is missing the AI pauses and asks for it in a masked input card |
| 🔒 **Security** | Salted SHA-256 password, path-traversal protection, Git argument-injection guards, XSS sanitization (DOMPurify), **short-lived HMAC tokens** (local requests no longer trusted by address alone), TLS auto-discovery, **self-signed certificates remembered by fingerprint** (re-asked when the fingerprint changes), per-instance cookie isolation |

---

## FAQ

See **[FAQ](docs/user-guide/FAQ.md)** (Chinese).

---

## License

Copyright (c) 2026 xulongzhe

Licensed under the MIT License
