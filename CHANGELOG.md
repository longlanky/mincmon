# ✨ mincmon Changelog

## v1.4.0 — Every name remembers its DNS server 🏷️
*Minor bump: a host's names are now stored separately, each with the resolver that produced it. Existing `.ml.txt` lists load unchanged.*

> End-user TL;DR: if one IP has both a public and an internal name, `R` now asks the right DNS server for each.

### 🆕 What changed

* 🔄 **Re-resolve (`R`) asks each name's own servers.** A host used to have one resolver for all its names, so mixing system DNS and an internal server on one IP sent every name to the internal one. A name found through several servers is now looked up on all of them, the system resolver included.
* 📝 **Lists keep every resolver.** A host whose names came from different servers is saved as one row per server (`10.0.0.1,a.com` and `10.0.0.1,b.corp,10.0.0.53`). Other hosts keep their single row. Older versions can read these files, but keep only one resolver per host.
* 🔎 **PTR names (`n`) record who gave them.** A name looked up through `9.9.9.9` used to be shown as `via system DNS`.
* 🖥️ **The detail line shows the resolver of each name:** `a.com via system DNS, b.corp via 10.0.0.53`.

### 🐛 Fixes

* 👯 **No more repeated names** like `a.com, a.com, b.com` when lists that share a host are combined.
* 🔤 **Names ignore case and a trailing dot,** so `Example.com` and `example.com` are one name and `r` finds either.
* 🎲 **The recorded resolver is predictable.** When several servers returned the same address, the fastest one was recorded; now it's the one you listed first.
* 📌 **The resolver you enter in `R` no longer changes existing names.** It applies to that run and to the hosts it adds.
* 🔢 **`Loaded N host(s)` counts hosts,** not rows.

## v1.3.1 — Safer selection, honest errors & narrow terminals 🛠️
*Patch release: bug fixes only. `.ml.txt` lists, flags and keys stay compatible.*

> End-user TL;DR: `d` now only ever deletes the host you selected, typos in the DNS prompts no longer resolve nothing or go to the wrong server, and the important parts of the screen fit in 80 columns.

### 🐛 Critical bugs fixed

* 🎯 **`d` could delete the wrong host.** The cursor kept its row number when rows shifted, so if the selected host left the `up`/`down` view, or a new event arrived in `deltas`, the next `d` hit its neighbour. The selection now follows the host; if the host is gone, nothing is selected until you press `↑`/`↓`.
* 🏠 **Deleting `fe80::1%eth0` also removed `fe80::1%eth1`.** `d`, and `r` with a zone, now remove exactly that host. `r` with a plain `fe80::1` still matches every zone.
* 🏷️ **A typo at the record-type prompt resolved nothing** (broken since v1.2.0), and at startup that ended the program. It now says so and resolves both types. `A, AAAA` with a space works too.
* 🔎 **A mistyped resolver silently became the system resolver,** which could give wrong answers or leak internal names. The prompts now ask again. `--resolver 1.1.1.1:5353` is refused instead of quietly using port 53, and `system` is accepted at every resolver prompt.
* 🐧 **`ping` fallback errors looked like outages.** If the `ping` binary can't run (no permission, network unreachable), the host's detail line now shows its message.
* 🌊 **Resuming from pause sent every probe at once, twice.** Resume now spreads them out like a normal start.

### 🎨 Smaller fixes

* 🖥️ **Narrow terminals:** the view, `⏸ PAUSED` and `⚠ N new` now come first in the title, and `? help  q quit` always show in the hint bar.
* 📐 **Steady columns:** the STATUS column has a fixed width, so the table no longer jumps when a host is confirming a change, and `PENDING` is no longer cut off.
* 🧭 **Flap detection works at any interval.** It could never trigger with `-i` above about 33s (6.6s for RAPID). The windows now grow with the interval and `--confirm`; defaults are unchanged.
* ⏱️ **First probes go out within 2 seconds** at any interval. With `-i 60s` a new host could wait 58 seconds for its first probe.
* 🔍 **Filtering `deltas` finds hosts inside collapsed subnets,** and also matches by state.
* ⌨️ **`?` closes the help it opened.** Text typed quickly after a shortcut (`a` then an address) goes into the prompt instead of triggering other keys, such as `q`.
* ↩️ **`Enter` on an event of a removed host** says so instead of selecting an unrelated host. If a filter hides the host, the filter is cleared.
* 💾 **Saving over a list keeps its permissions and `#` comments.** A `0600` file used to become world-readable.
* 📈 **Jitter is now the average change between consecutive replies,** not max minus min.

## v1.3.0 — Delta monitoring, reverse DNS lookup & GPL-3.0 licensing

### 🔔 Delta monitoring & UI

* 📋 **Classic `all` view remains the default; `Tab` cycles `all → up → down → deltas`.** The `deltas` view is a newest-first feed of confirmed state changes (`09:41:03 192.168.1.5 DOWN→UP (was down 4m32s)`) with collapsed subnet clusters below it (`Enter` expands a cluster, or jumps from a feed line to its host). Hosts with no origin subnet (single IPs, domains, loaded lists) list flat. While you're in another view, a **`⚠ N new`** badge in the title counts unseen changes; opening deltas clears it. The last 500 events are kept (drops are counted in the header).
* 🔎 **Reverse DNS (PTR) lookup (`n`).** Look up the selected host's hostname via PTR record using the system resolver (blank/`system`) or custom resolver IP(s) (or `--resolver` when set). IP-only hosts get their hostname set immediately; hosts that already have a different hostname prompt `(y/N)` before replacing it (trailing dots stripped, resolver provenance kept).
* 🧘 **Confirmed state changes (`--confirm`, key `c`).** A flip now needs 3 consecutive opposing probes by default (1–10, changeable live), everywhere in the UI. Baselines stay instant and silent: a host's first probe sets its state with no feed entry, whenever it joins. While confirming, the status shows `?2/3`. Impact: one lost packet no longer manufactures a down/up pair of "events".
* 🌊 **Flap tracking.** 4 confirmed changes in 5 min → **FLAPPING**, 4 in 1 min → **RAPID**; per-change feed lines stop, one line marks the start (and any escalation), and a “settled as UP/DOWN (N changes while flapping)” line closes it out after 5 (RAPID: 2) stable minutes.
* 🧭 **Explicit ranges + subnet origins.** Add `192.168.1.10-192.168.1.50`, shorthand `192.168.1.10-50`, or IPv6 ranges; ranges may cross /24s, and hosts remember the subnet/range they came from for clustering (first origin wins; not persisted to `.ml.txt`). Removal by range works too.
* 🏳️ **Network/broadcast prompt.** Blank-refining a subnet now asks whether to include its network+broadcast addresses (IPv6: subnet-router anycast): `y` = this subnet, `a` = always this session, Enter/`n` = previous behaviour. Refined offsets that list 0/last were always honoured and still are.
* 🚧 **One 1024-host cap per session.** Adds/loads/re-resolves that would push the total past 1024 are refused whole, with counts, instead of silently truncating mid-list. (A single oversized subnet still expands to its first 1024 hosts with a warning, as before.)
* 📝 **Delta report (`S`).** Saves the event feed as plain text (header with probe settings and current up/down/flapping counts, one line per change, dropped-event note). `s` still saves `.ml.txt` lists.
* 🧪 Tested: new unit tests for range parsing/expansion, confirm-N and flap state machines, event-log capping, network/broadcast prompts, the session cap, confirm/report flows, and deltas-view construction/navigation; `go test ./...` green and `go vet` clean on Linux, Windows and macOS. A PTY smoke run verified all four views, the include prompt, cluster display and report saving end to end.

### 📜 Licensing

* ⚖️ **mincmon is now licensed under the GNU GPL v3 or later.** Every source file carries a copyright and SPDX license header, and `mincmon -version` prints the copyright and license notice. Impact: you're free to use, modify and share mincmon, and anyone who redistributes it must keep it open under the same terms. 🔓
* 📦 **Release bundles include license notices.** `build.sh` now writes `LICENSE` and `THIRD_PARTY_NOTICES.txt` into `dist/`. The notices cover the Go runtime and every bundled third-party library, generated from what is actually linked into the binaries. 🧾

## v1.2.0 — Pause, re-resolve & richer host insight 📊
*Minor bump: new user-facing features plus a few small fixes. No breaking changes — `.ml.txt` lists, flags and keys you already use behave exactly as before.*

> End-user TL;DR: you can now **pause and resume probing**, **re-resolve your domains without restarting**, see **RTT min/avg/max + jitter** for the selected host, and hit **`?` anytime for a full key reference**. Quitting is also instant now. 🎉

### 🆕 New features — what you get

* ⏸ **Pause / resume probing (`p`)** — suspend all probing with one keypress (useful on metered links, laptops, or while debugging a network). A probe already in flight finishes and is recorded; no new probes are sent until you press `p` again. The title bar shows a clear **`⏸ PAUSED`** badge so you never wonder why nothing is updating. Impact: no more killing the app just to take a break from probing. 🧘
* 🔄 **Selective domain re-resolve (`R`)** — domains move (CDNs, failovers, dynamic DNS). Press `R` and choose **which** domains to refresh (blank = all), then choose the resolver: **blank uses each domain's original resolver**, `system` forces the system one, or an explicit IP list overrides for that run. mincmon remembers which resolver produced each entry (a new optional third field in `.ml.txt`; old files load unchanged), and re-resolve queries every server that ever produced a label so DNS changes from any of them are seen. The footer detail line now shows the provenance (`via 10.0.0.53` / `via system DNS`). Impact: DNS changes show up in seconds, per-domain — no restart, no re-adding everything. 🚀
* 📈 **RTT statistics for the selected host** — the footer detail line now shows **min / avg / max RTT, jitter (max−min), and total probes sent**, computed over the last 60 probes. Impact: spot latency spikes and flakiness at a glance instead of eyeballing the sparkline. 🔬
* ❓ **Help overlay (`?`)** — a full key reference covering everything, including the keys that were never shown in the hint bar (`j/k`, `g/G`, pgup/pgdn, space, Esc clears filter). Any key closes it. Impact: no more reading the README mid-session. 📖

### 🐛 Fixes — quieter, tidier under the hood

* ⚡ **Quitting is now instant** — `q` / Ctrl+C used to stop every worker (blocking on in-flight probes) *before* closing the UI, so quitting with slow or timing-out hosts could freeze the screen for up to a timeout. Now the UI closes immediately and workers are stopped right after. Impact: no more "hang on quit". 👋
* 🧵 **No more stranded prompts on quit** — quitting while an add/remove/save prompt was open left its background flow goroutine blocked forever. It is now cancelled cleanly. Impact: tidy shutdowns, always. 🧹
* 🖥️ **Startup error path no longer double-closes the probe backend** — a bad `-f` file closed the backend twice; the second close's error was silently dropped. Impact: cleaner startup failures. 🚪
* 🔎 **`ping6` binary lookup only happens for IPv6** — the fallback backend searched for `ping6` even in IPv4-only mode, wasting a PATH scan at startup. Impact: negligible, but it's correct now. 🐧
* 🧾 **Record-type parsing de-duplicated** — the interactive and strict parsers were two copies of the same logic that could drift. They now share one implementation. Impact: future parsing fixes land in both paths. 🔧

### 🧪 Tested

* New monitor test covers pause → no probes sent → resume → probing continues. 🤖
* `go test ./...` green; `go vet` clean on Linux, **Windows and macOS** cross-compilation. ✅

---
*Upgrade: replace the binary (`./build.sh`), keep your `.ml.txt` files — fully compatible. New keys: `p` pause, `R` re-resolve, `?` help. Note: `--resolver`-flagged runs re-resolve **all** domains with the flagged resolvers (the interactive domain picker only appears without the flag).*

## v1.1.0 — Stability & correctness pass 🛠️
*Previous release treated as `1.0.0`. This is a **minor bump to `1.1.0`**: lots of bug fixes + user-visible reliability wins, no major breaking changes.*

> End-user TL;DR: fewer silent surprises, clearer error messages, safer saves/loads, faster DNS, and no more accidental quits. Upgrade and keep your `.ml.txt` files — they're fully compatible. 🎉

### 🐛 Critical bugs fixed — you’ll notice these

* 🧵 **Overlapping prompts could freeze the TUI** — pressing `a / r / s / l` quickly used to start two flows at once, overwriting the prompt and leaking the first one. Now the UI correctly shows `busy` and blocks a second flow until the first finishes. Impact: no more stuck prompts. 🧊 → ✅
* 🔗 **Link-local zones no longer cross-talk** — `fe80::1%eth0` vs `%eth1` shared the same reply matcher, so replies could go to the wrong host. Now zones are matched correctly. Impact: link-local monitoring is trustworthy. 🏠
* ⚠️ **Refinements outside the subnet now warn** — `10.0.0.0/24` + `300` used to silently give you 5 hosts with no message, and a fully out-of-range refinement gave 0 hosts with silence. Now you see `! N refined offset(s) outside … skipped` and `! matched no hosts`. Impact: typos don’t silently drop hosts. 🔍
* 🏷️ **Domain labels now merge on re-add** — adding `1.1.1.1` from `a.com` then again from `b.com` used to keep only `a.com`. Now it becomes `a.com, b.com`, same as initial dedupe. Impact: multi-domain IPs keep all names. 📛
* 📂 **Loading a list dedupes + reports problems** — TUI Load used to skip dedupe, silently drop bad rows, and confuse files named `1`. Now it dedupes, says `Loaded 38 host(s) from infra.ml.txt (2 bad row(s) skipped)`, says `No hosts in …` for empty files, and a real file always wins over a number. Impact: loads are predictable. 📥
* 🔍 **Remove by IP handles zones / 4-in-6** — `RemoveMatching` compared zones asymmetrically, so `::ffff:10.0.0.1` or `fe80::1%eth0` might not match. Now both sides are normalised. Impact: `r` / `d` actually removes what you typed. 🗑️
* 🏷️ **Labels tolerate `a.com,b.com`** — hand-edited lists without a space after the comma used to duplicate to `a.com,b.com, b.com`. Now `,` + trim is used. Impact: hand edits don’t snowball. ✏️

### ⚡ Reliability & performance — quiet but important

* 💓 **Steady probe rhythm** — workers used `probe + sleep(Interval)`, so effective period was `Interval + probe_time`. Now immediate first probe + `ticker(Interval)`. Impact: `2s` really means `2s`. ⏱️
* 🧹 **Clean shutdown** — `Stop()` only cancelled; now it `Wait()`s for workers. Plus SIGINT/SIGTERM handling in `main`. Impact: `q` / Ctrl-C doesn’t leave ping processes hanging. 👋
* 🧠 **History memory capped** — per-host history reslice retained a growing backing array. Now copies to a fixed 60-entry array. Impact: long runs with 1000 hosts stay lean. 📉
* 💥 **Exec backend capped at 32 concurrent pings** — 1000 hosts on the `ping binary` fallback used to fork-bomb. Now a semaphore queues them. Impact: fallback mode is safe on big lists. 🐧
* 🌐 **DNS is parallel + follows CNAMEs** — custom-resolver lookups were sequential (`types × resolvers × 3s`) and dropped CNAME-only answers (common with CDNs). Now parallel per-type/per-server + up to 8 CNAME hops. Impact: `example.com` behind a CDN resolves, and multi-resolver setups are ~Nx faster. 🚀
* 💾 **Atomic saves** — `Save` truncated in place; crash = corrupt list. Now temp-file + rename. Empty list = empty file (was `\n`). `#` comment lines allowed and skipped. Impact: your saves survive crashes. 🛡️
* 🔌 **Backend close errors no longer swallowed** — `dual.Close()` now `errors.Join`s v4/v6 errors. Impact: shutdown issues surface in logs. 🔎

### 🎨 UX polish — small changes, less confusion

* ⌨️ **`e` no longer quits** — `e` was an accidental-quit trap (e.g. typing fast near `r`/`q`). Now only `q` / `Ctrl+C`. Impact: fewer “oops I quit” moments. 🙈 → 😌
* 📊 **Loss sort is now ascending like the rest** — was descending (worst first) while latency was ascending. Now `o` cycles consistently; use `O` to reverse. Impact: sorting is predictable. 🔢
* 💬 **Clearer messages** — `Add` says `Nothing matched (refinement was empty…)` when appropriate, `Load` says `(0 new - already monitored)`, `Save` prompt says `extension auto-appended if missing`, subnet typos like `10.0.0.0/33` warn `looks like a subnet… treating as domain`. Impact: less guessing. 💡
* 🖥️ **CLI fail-fast** — `mincmon 10.0.0.1 -i 1s` used to DNS-lookup `-i`. Now errors `flags must come before targets`. `--records foo` now errors instead of silently using `both`. `--resolver 1.1.1.1,` trailing comma tolerated. `-f` bad rows reported. `fail()` now returns exit codes without skipping `Close()`. Impact: copy-paste flag mistakes are obvious. 🚦
* 🪟 **Windows: honest zone errors + cancellable probes** — unknown `%zone` used to silently probe scope 0 (timeout). Now `unknown zone "foo"` errors. Blocking `IcmpSendEcho` now runs in a goroutine with `ctx` select, so quit doesn’t hang. Reply bounds-checked. Impact: Windows link-local actually tells you what’s wrong. 🪟

### 🔧 For contributors / tech notes

* `HostCount` / `Expand` no longer rely on 32-bit `int` shift tricks or `1<<64` wrap — explicit `uint64(1)` paths. 🧮
* `ParseRefine` negative-remaining guard (`cap-len < 0`) avoids `uint64` wrap. 🛡️
* `Remove` order filter allocates new slice instead of `order[:0]` in-place trick. 📋
* `TUI refresh()` allocates new rows slice; `promptReq` copies loop var + guards double-prompt. 🧵
* `exec` normalises `4-in-6 → 4` but preserves v6 zones; `socket receive` does zone-aware fallback matching. 🔗
* Tests: `TestExpand` updated for new warn-on-skip; `go vet ./... + windows + darwin` clean; `go test ./...` green. ✅

---
*Upgrade: replace binary (`./build.sh`), keep `.ml.txt`. No migration needed.*
