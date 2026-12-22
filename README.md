# itemize-ynab

`bin/itemize-ynab -config config.local.yaml walmart -days 14`

A personal command-line tool that splits Walmart card charges in YNAB by item
category. It reads your Walmart orders (and the card charges Walmart actually
made for them), asks an LLM to put each item in one of your YNAB categories,
finds the matching YNAB transaction your bank imported, and categorizes or
splits it. It never creates a transaction. Each category
gets its share of what the order was charged (tax, fees and tip spread in
proportion to its item subtotal), and when Walmart charges an order in pieces
each piece is filled with as few categories as possible (section "How an
order's charges are split" below). Runs are repeatable:
a charge already processed is guarded against a second write by its record in
the local database and by a marker in the transaction's memo. The known gaps (a
write that times out after YNAB applied it, and `-force`) are described in
section 8.

What it deliberately does not do (v1):

- Monarch Money, Costco, Amazon. Walmart and YNAB only.
- Refunds. A refund is detected and reported as `skipped`, never changed.
- Run as a hosted service, web UI or OAuth app. It uses a YNAB Personal Access Token.
- Log in to Walmart for you. You sign in with your own browser; on macOS the tool
  can then take the session from Chrome (section 3).

Design is based on [eshaffer321/itemize](https://github.com/eshaffer321/itemize)
and the Walmart client is
[eshaffer321/walmart-client-go](https://github.com/eshaffer321/walmart-client-go) v2.
It has been run against a live Walmart account and a real YNAB plan, including
an immediate rerun that wrote nothing; see `docs/DECISIONS.md` for what is still
open.

## 1. Requirements and install

- Go 1.27.2 and golangci-lint 2.14.0, both pinned in `.tool-versions` (asdf). The `go` directive in `go.mod` matches the Go pin.
- A YNAB account with a Personal Access Token, a Walmart account, and an LLM API
  key (Anthropic or OpenAI).

Download a prebuilt binary for macOS, Linux or Windows from
[Releases](https://github.com/postalservice14/itemize-ynab/releases), or install
or build from source:

```
go install github.com/postalservice14/itemize-ynab/cmd/itemize-ynab@latest
make build            # writes bin/itemize-ynab
bin/itemize-ynab version
```

Releases are cut by pushing a `v*` tag; `.github/workflows/release.yml` runs the
tests and GoReleaser (`.goreleaser.yaml`).

Other targets: `test`, `lint`, `vet`, `cover`, `tidy`, `check` (vet, lint, tests).

## 2. Configuration

Copy the example and edit the copy. `config.local.yaml` is git-ignored.

```
cp config.yaml config.local.yaml
bin/itemize-ynab -config config.local.yaml ynab accounts
```

The `-config` flag defaults to `config.yaml` in the current directory and must
come BEFORE the command. The shipped `config.yaml` is an example with a
placeholder account ID, so using it as-is fails the account check. Its
`category_overrides` example (`"Pet Supplies": "Pets"`) fails the same live check
unless your plan has a category named "Pets": change or remove it.

| Key | Default | Meaning |
|---|---|---|
| `ynab.token` | required | Set to `"${YNAB_TOKEN}"`. Secrets stay in the environment. |
| `ynab.plan_id` | `last-used` | YNAB plan (budget) UUID, or `last-used`. See the note below. |
| `ynab.flag_color` | `purple` | Flag for anything that needs a human. One of red, orange, yellow, green, blue, purple. |
| `ynab.accounts` | none | Map of card last 4 digits (quoted) to a YNAB account ID. Restricts matching to that account. |
| `ynab.category_overrides` | none | Map of categorizer output name to an existing YNAB category name, applied after categorization. |
| `ynab.tip_category` | none | YNAB category for a driver tip that Walmart charges on its own. Unset, the tip is split in proportion to the items' categories. Must be an eligible category. |
| `ynab.match_window.days_before` | 2 | How many days before the charge date a YNAB transaction may sit. |
| `ynab.match_window.days_after` | 10 | How many days after. |
| `ynab.split_in_place` | `auto` | `auto` or `always`; see below. |
| `ynab.itemize_max_items` | 10 | An order with at most this many items is split one item per split instead of by category; 0 turns it off. See below. |
| `database.path` | `itemize-ynab.db` | SQLite file. A relative path resolves against the config file's directory, not the working directory. |
| `walmart.cookie_file` | `~/.walmart-api/cookies.json` | Walmart cookie store. A leading `~` is the home directory. |
| `walmart.chrome_window` | `false` | macOS: refresh the Walmart cookies before each run from a separate Chrome window with its own Walmart sign-in. See section 3. |
| `walmart.chrome_profile` | none | macOS: refresh them from your normal Chrome profile (`Default`, `Profile 1`) instead. Needs Full Disk Access. |

Rules that apply to the whole file:

- `${VAR}` references are expanded from the environment anywhere in a value. An
  unset or empty variable is an error naming the variable.
- Unknown keys inside `ynab`, `database` and `walmart` are rejected, so a typo
  does not silently drop a setting. Unknown top-level sections are ignored.
- Every problem is reported at once, and every override target and mapped
  account is checked against your live YNAB plan at the start of each run.
  Failures exit with code 1.

`plan_id`: there is no command that lists plans. With `last-used`, `default`, or
any other value that is not a UUID, the plan behind the name can change between
runs, so the local cache of YNAB transactions (section 8) is bypassed: every run
makes one full transactions read for its window and nothing is cached. Put the
explicit plan UUID (the one in the app.ynab.com URL while the plan is open;
unverified here) in `plan_id` to enable the cache, after which runs fetch only
the changes since the last run.

`split_in_place`: whether a charge spanning several categories is split on the
matched transaction itself.

- `auto`: try it; after the first rejection in a run, stop trying for the rest
  of that run and flag later multi-category charges for a manual split
  (`needs_manual_match`). The next run tries again.
- `always`: try it on every charge; a rejected charge is still flagged for a
  manual split.

The earlier `never` value (always create a separate split next to the original)
is gone with transaction creation, and is now a config error.

`probe-split` showed on 2026-10-09 that YNAB accepts an in-place split on a plain card transaction (section 4). YNAB cannot un-split it through the API.

Find the IDs and names to put in the file:

```
bin/itemize-ynab -config config.local.yaml ynab accounts           # ACCOUNT  ID  TYPE
bin/itemize-ynab -config config.local.yaml ynab categories         # CATEGORY GROUP ID
bin/itemize-ynab -config config.local.yaml ynab categories -eligible   # only what the LLM may use
```

Hidden and closed entries are marked. Eligible categories exclude hidden and
deleted ones, YNAB's internal categories and the Credit Card Payments group. A
category name that exists in more than one group is ambiguous: an override target like that is rejected, and a charge the model assigns to it fails.

By default every other category is eligible, including income, bill and savings
categories that a grocery item should never land in. List the ones to keep out
under `ynab.exclude_categories` (names, case-insensitive, matched in any group).
The categorizer is never offered them, `ynab categories -eligible` and the
`probe-split` default leave them out, and a `category_overrides` target that is
excluded is rejected. Every entry must name a category in the plan: a misspelled
entry fails the live check instead of silently excluding nothing.

### How an order's charges are split

Walmart often charges one order in several pieces (a delivery can come through
as six charges plus the driver tip a day later), and it does not say which items
each piece paid for. So the tool splits the order, not each piece on its own:

- Each category's total over the order's charges is its share by item subtotal,
  so tax, fees and tip are spread proportionally and your category totals for the
  order are exact.
- The pieces are then filled from those totals, largest piece first and largest
  category first. Most small pieces end up in one category. Which category a
  given piece gets is a bookkeeping choice, not a fact about what it paid for.
- A charge that is exactly the order's driver tip (only when one charge equals
  the tip and the other charges add up to the order total) is split on its own,
  in proportion to the items' categories, and the other charges are filled as
  above; each category's order total still includes its share of the tip, to
  within a cent. With `ynab.tip_category` set, the tip charge goes to that
  category instead, with the memo "Driver tip".

An order with at most `ynab.itemize_max_items` items (10 by default; a line
like "Bananas x3" counts once) is split per item instead: each item is its own
split in its category, with its share of tax and fees and the item's name as
the memo, so fixing a wrong category means changing one line. Two groceries
become two grocery lines. The pieces are filled the same way, items in place of
categories, so an item can show on two pieces. A driver tip charged on its own
still splits by category, and an order with a negative line (a coupon) is
always split by category. A one-item order is still just categorized.

The plan covers every charge of the order, written or not, so later runs give
the same answer as long as Walmart's charges and the item categories do not
change. A charge Walmart adds later (an adjustment, or a tip that is not
recognized as one) changes the plan for the charges still to be written, and
the order's category totals can then be off by that charge's share.

### Environment variables

| Variable | Meaning |
|---|---|
| `YNAB_TOKEN` | YNAB Personal Access Token, referenced from the config. |
| `CATEGORIZER_PROVIDER` | `anthropic` or `openai` to force a backend (case-insensitive). Unset: auto-detect from the keys. Anything else exits 1. |
| `ANTHROPIC_API_KEY` (alias `CLAUDE_API_KEY`) | Anthropic key. |
| `ANTHROPIC_MODEL` | Anthropic model. Default `claude-haiku-5-5`, which has not been verified against the live API. Set it explicitly if the default is rejected. |
| `OPENAI_API_KEY` (alias `OPENAI_APIKEY`) | OpenAI key. |
| `OPENAI_MODEL` | OpenAI model. Required when OpenAI is used; there is no default. |

The binary reads only the process environment, never a `.env` file. To keep the
variables in a git-ignored `.env`, use [direnv](https://direnv.net): the
committed `.envrc` loads `.env` when you enter the repo, after a one-time
`direnv allow`.

With both an Anthropic and an OpenAI key set and `CATEGORIZER_PROVIDER` unset,
Anthropic is used.

`ANTHROPIC_BASE_URL` and `OPENAI_BASE_URL` are honored when set in the
environment; they are intended for testing. An ambient variable meant for
another tool would receive your API key, so unset them before running. The LLM
clients never follow an HTTP redirect, so the key is not forwarded to a
redirect target.

Create a YNAB token in the YNAB web app: Account Settings, Developer Settings,
New Token. YNAB limits each token to 200 requests per rolling hour. The LLM
provider receives item names and the list of your category names; it does not
receive amounts, card numbers or account IDs. In the same call it returns a
short name for each item ("Great Value Whole Vitamin D Milk, 1 Gallon" becomes
"Milk"), and memos list those short names. When the model gives no usable short
name, the full Walmart name is used. Each name is followed by the item's share
of what you paid, tax, fees and tip included, so "Milk ($3.77), Bread ($2.71)"
tells you how much to move if you recategorize an item. The shares in a memo add
up to the category's total for the order. On an order paid in several charges,
a category split over two charges shows the same order-level shares on both.

## 3. Cookies are the only Walmart credential

There is no Walmart API. The tool replays a browser session, so it needs a
session from your own logged-in browser.

### From a Chrome window of its own (macOS, recommended)

Set this once:

```yaml
walmart:
  chrome_window: true
```

Then one command does everything:

```
bin/itemize-ynab -config config.local.yaml walmart
```

- Each run (dry runs included) opens a separate Chrome window at your Walmart
  orders, waits for Chrome to save the session (Chrome does that every 30
  seconds), closes the window, copies the walmart.com cookies into the cookie
  store and goes on.
- The first time, sign in to Walmart in that window. It remembers you, and has
  nothing to do with your normal Chrome, which can stay open. It waits up to 5
  minutes for a sign-in.
- If Walmart blocks a run or your sign-in expired, run
  `bin/itemize-ynab -config config.local.yaml walmart login`. The same window
  stays open for you to sign in or answer Walmart's check; quit it with Cmd+Q.
- The window needs no Full Disk Access and no keychain access. Its data is in
  `chrome-window` next to the cookie store, readable only by you, but its cookies
  are not protected by the keychain. Use it for Walmart only.
- If the session cannot be read, the run stops with exit code 1.
- Request headers and the `getOrder` hash from an earlier cURL import are kept.
  If runs stay blocked with a fresh session, do one cURL import to renew them.

### From your normal Chrome profile (macOS)

`walmart.chrome_profile: "Default"` reads the profile you already use instead (the
last part of "Profile Path" on `chrome://version`), and opens no window. It needs
two broad permissions:

- Since macOS 27, apps cannot read Chrome's folder unless they have Full Disk
  Access, which gives your terminal, and everything run in it, access to all your
  files.
- macOS asks to use "Chrome Safe Storage" in your keychain. "Allow" asks again
  next time. "Always Allow" trusts macOS's `security` command, so any program
  running as you could then read Chrome's cookies.

The profile's cookies replace the store if they changed after the session in the
store was taken; the log says which one the run uses. After a block, open
`https://www.walmart.com/orders` in that profile and wait a minute before you run
again. Set only one of the two options.

### From a cURL capture (any platform)

Create or refresh the cookie store by hand. The numbered browser steps come from the
client library's docs and are unverified here:

1. Log in to walmart.com in Chrome or Firefox and open `https://www.walmart.com/orders`.
2. Click "View details" on any order.
3. Open DevTools (Cmd+Option+I or F12), Network tab, and refresh the page.
4. In the Network filter type `getOrder`. Right-click that request, Copy, Copy as cURL.
5. Import it, from the clipboard on macOS (nothing is written to disk):

   ```
   pbpaste | bin/itemize-ynab -config config.local.yaml walmart import-curl -
   ```

   or from a file (`import-curl <file>`). If you saved a file, delete it
   afterwards: it holds live session cookies. Only the name `curl.txt` is git-ignored.

The command prints `cookie store written to <path>` and makes no network call.

- The capture must contain the `CID`, `SPID` and `auth` cookies; otherwise it
  fails with a message naming the missing one. Walmart's other cookies and a
  few request headers (including the `getOrder` query hash) are stored too.
- `import-curl` reads only the `walmart:` section of the config, so it runs
  without `YNAB_TOKEN`; problems elsewhere in the config surface on the next run.
- Running it again REPLACES the existing store.
- The file is created with permission 0600 and its directory 0700. Never commit
  it. The tool rewrites the file during runs, so it must stay writable.
- The request name and the cookie lifetime come from the client library's docs; unverified live.

A stale session or bot challenge shows up as a stopped run: the summary ends
with a `STOPPED EARLY: Walmart blocked: stale session` (or `bot challenge`,
`rate limited`) block that tells you to refresh the cookies, stderr says
`error: stopped early: ...`, and the exit code is 3. Charges finished before
the stop keep their results. Refresh the cookies and run again.

## 4. Usage

```
itemize-ynab [-config path] <command>
```

| Command | What it does |
|---|---|
| `version` | Print the version (`itemize-ynab dev` for a local build). |
| `ynab accounts` | List accounts: name, ID, type. |
| `ynab categories [-eligible]` | List categories: name, group, ID. |
| `ynab probe-split [-yes] [-categories "A,B"] <txn-id>` | Try an in-place split on ONE real transaction. Without `-yes` it only shows what it would do (the two categories and the exact amounts) and exits 1. `-categories` picks the two categories to split into (comma-separated, case-insensitive, must be categories the categorizer may use, so a name with a comma cannot be chosen); without it the first two eligible categories are used. |
| `walmart login` | Open the tool's Chrome window to sign in to Walmart, and save the session when you quit it (section 3, macOS). Takes no flags. |
| `walmart import-curl <file\|->` | Write the cookie store from a cURL capture (section 3). Takes no flags. |
| `walmart [-dry-run] [-days N] [-max N] [-force] [-verbose]` | The main run. |

`walmart` flags:

| Flag | Default | Meaning |
|---|---|---|
| `-days N` | 14 | Look at orders from the last N days. Must be at least 1. |
| `-max N` | 0 (no limit) | Process at most N orders, taking the newest first (assumes Walmart lists newest first; unverified live). Counts orders, not charges. |
| `-dry-run` | off | Decide and print; see below. |
| `-force` | off | Reprocess charges already recorded; see below. |
| `-verbose` | off | Debug logs, and the proposed split (category and amount) under each row. |

Logs go to stderr; the summary goes to stdout. A usage mistake prints the usage text and exits 1.

### Recommended first run

Run these in order, each with the binary and your config file. Set up
scheduling (section 7) only after the whole sequence succeeded.

1. Pick a throwaway, non-split, non-transfer transaction and run the probe
   WITHOUT `-yes` first:

   ```
   bin/itemize-ynab -config config.local.yaml ynab probe-split <txn-id>
   ```

   It reads the transaction and your categories, prints what it would do and
   refuses (exit 1) without writing. By default it splits into the first two
   eligible categories in your plan; to choose which two categories the test
   touches, add `-categories "Groceries,Household"` (see `ynab categories
   -eligible` for the names). Then run it with `-yes`, which performs a real
   write on that throwaway transaction:

   ```
   bin/itemize-ynab -config config.local.yaml ynab probe-split -yes -categories "Groceries,Household" <txn-id>
   ```

   It splits the transaction in two, reports the verdict (`split-in-place
   WORKS`, `REJECTED (400)` or `IGNORED (200 but no subtransactions saved)`) and
   tries to revert. If the split works, YNAB may not allow reverting it through
   the API; the command says so and you fix that one transaction by hand in the
   app. Record the verdict in `docs/DECISIONS.md`.
2. Compare the proposed splits with 3 real orders:

   ```
   bin/itemize-ynab -config config.local.yaml walmart -dry-run -days 30 -verbose
   ```

3. Write one order, then inspect that transaction in the YNAB app:

   ```
   bin/itemize-ynab -config config.local.yaml walmart -max 1
   ```

4. Run the same command again and confirm nothing changes (`already_processed`).

### Dry run

A dry run makes no YNAB writes and records nothing in the database, and the
summary is labelled `DRY RUN`. It still reads Walmart, still calls the LLM (it
spends tokens, and needs the key), still reads YNAB, and may refresh the local
cache of YNAB transactions (section 8). It also creates the database file if it
does not exist yet. In a dry run `auto` mode always reports `split_in_place`
with a note, because acceptance cannot be known without writing.

### `-force`

`-force` skips the database check for charges already recorded, so they are
processed again. It does not turn off the memo-marker protection: a transaction
already carrying `[itemize:...]` is invisible to matching, so a forced rerun of a
charge that was categorized, split or flagged normally ends `skipped`. To have
a flagged `needs_manual_match` transaction tried again, remove `[itemize:...]`
from its memo in YNAB, then run with `-force`.

## 5. Outcomes

Each card charge gets one row. An order paid by two cards, or charged twice,
produces two rows.

| Outcome | Meaning |
|---|---|
| `categorized` | The matched transaction had items in one category: its category was set and the marker appended to its memo (existing memo text is kept). |
| `split_in_place` | The matched transaction was turned into a split and YNAB's reply was checked to hold exactly that split. |
| `needs_manual_match` | YNAB rejected (or silently ignored) the in-place split, so the matched transaction was flagged and the marker appended to its memo. Nothing else changed: split it by hand in YNAB. The summary always lists the planned split under the row, even without `-verbose`. |
| `skipped` | Nothing written, nothing recorded, so the charge is retried next run. See reasons below. |
| `already_processed` | The database already has this charge. Nothing written, no LLM call. |
| `failed` | The charge or order could not be processed. Any failed row makes the exit code 2. |

When the bank posts several of an order's charges as one amount, that one
transaction is matched to all of them and split by their combined categories.
Each of those rows notes `paid together with N other charge(s) by one $X
transaction` and shows the same YNAB transaction ID.

`skipped` reasons you will see in the NOTE column:

- A ledger entry that is not a card charge: `gift card`, `non-card payment`,
  `refund`, `zero amount`. Also `order has no card charges`.
- `ambiguous match: candidates ... tie across accounts`.
- `no matching bank transaction yet; retried next run`: the bank has not
  imported it yet (or it sits outside the match window, in an unmapped account,
  or under a payee the pattern misses). The tool never creates the transaction;
  it waits for the import.
- `no usable date for the charge`.

`failed` reasons: an order that could not be fetched, a categorization failure
(LLM error, invalid reply after one repair attempt, order without items), a
category with no YNAB match, or a YNAB write error. A failure does not end the run; only a stop (exit 3) does.

The idempotency marker is `[itemize:walmart:<orderID>:<amountCents>:<n>]`,
appended to the memo, where `<n>` counts same-amount charges within the order.
A YNAB transaction carrying any `[itemize:` text is never matched again. Removing
the marker by hand makes it eligible again.

A matched transaction must have exactly the charge amount, a payee or import
payee matching Walmart, Wal-Mart, Wal Mart, WM Supercenter or WMT (case-insensitive),
a date within the match window of the charge date (the ledger's per-charge date,
or the order date when the ledger has none), and, if the card is mapped, the
configured account. Transfers, split transactions and deleted transactions never match.

Two charges with identical amounts on the same day in the same account (for
example two orders with the same total) cannot be told apart: each takes a
different transaction, the lowest transaction ID first, so they may be paired
with each other's transaction. The amounts and categories are then still right
only if the two orders split the same way; check such pairs by hand.

Sample output (normal run, from the test suite):

```
ORDER  AMOUNT   OUTCOME            YNAB TXN  NOTE
A-100  $5.00    categorized        tA
B-200  $73.50   split_in_place     tB1
C-300  -$12.99  skipped            -         refund: returned item
D-400  $185.83  failed             -         no category for "Towels"
E-500  $1.00    already_processed  tE        recorded as categorized

Totals: 1 categorized, 1 split_in_place, 1 skipped, 1 already_processed, 1 failed (5 total)
```

A dry run starts with `DRY RUN — no YNAB writes were made`, labels writing
outcomes `categorized (planned)` and so on, and ends `Totals (DRY RUN): ...`.

## 6. Exit codes

| Code | Meaning | What to do |
|---|---|---|
| 0 | Finished; no row failed. `skipped` rows are not failures. | Nothing. |
| 1 | Config, auth or usage error, a missing or empty cookie store, no LLM key, a fatal error before or during the run, or Ctrl-C. | Read the `error:` line on stderr. |
| 2 | The run finished but at least one row is `failed`. | Read the `failed` rows; rerun after fixing the cause. Completed charges are not redone. |
| 3 | Stopped early by a YNAB 429 or a Walmart block (stale session, bot challenge, rate limit). | Walmart: refresh the cookies (section 3). YNAB: wait, the limit is 200 requests per rolling hour. Then rerun. |

If both a failure and a stop occur, the code is 3.

## 7. Scheduling

Both examples are untested templates. Use absolute paths everywhere (cron and
launchd start with a nearly empty environment), put `-config` before `walmart`,
and use a small `-days` (7 or so): every run fetches every order in the window
from Walmart before it can tell which are already done.

Keep secrets out of the crontab and the plist: put them in a 0600 env file and
source it from a wrapper script.

```
mkdir -p ~/.config/itemize-ynab ~/Library/Logs/itemize-ynab
# first time only: never truncates an existing env file
[ -e ~/.config/itemize-ynab/env ] || install -m 600 /dev/null ~/.config/itemize-ynab/env
# then add NAME=value lines to it
```

`~/.config/itemize-ynab/run.sh` (`chmod 700`):

```sh
#!/bin/sh
set -eu
set -a
. "$HOME/.config/itemize-ynab/env"
set +a
exec /Users/YOU/bin/itemize-ynab \
  -config /Users/YOU/.config/itemize-ynab/config.local.yaml \
  walmart -days 7
```

Cron (daily 07:15; output appended to a log):

```
15 7 * * * /Users/YOU/.config/itemize-ynab/run.sh >> /Users/YOU/Library/Logs/itemize-ynab/run.log 2>&1
```

launchd, `~/Library/LaunchAgents/com.example.itemize-ynab.plist`, then
`launchctl load` that file:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>com.example.itemize-ynab</string>
  <key>ProgramArguments</key>
  <array><string>/Users/YOU/.config/itemize-ynab/run.sh</string></array>
  <key>StartCalendarInterval</key>
  <dict><key>Hour</key><integer>7</integer><key>Minute</key><integer>15</integer></dict>
  <key>StandardOutPath</key><string>/Users/YOU/Library/Logs/itemize-ynab/out.log</string>
  <key>StandardErrorPath</key><string>/Users/YOU/Library/Logs/itemize-ynab/err.log</string>
</dict>
</plist>
```

The summary lands in the stdout log and the slog lines in the stderr log (with
cron's `2>&1` they share one file). Exit 3 with a `Walmart blocked` reason is
the signal that the cookies need refreshing; neither scheduler notifies you, so
check the log or extend the wrapper. With `walmart.chrome_window` set, a
scheduled run opens its Chrome window by itself, so you must be logged in to the
Mac. A cURL import cannot be scheduled.

Runs are serialized by a lock file next to the database
(`<database.path>.lock`). A `walmart` run (dry runs included) that overlaps
another one does not wait: it exits 1 with `another itemize-ynab run is in
progress (lock: <path>)` before any network call. The lock is released when the
run ends, and the operating system drops it if the process dies, so there is no
stale lock to delete. `import-curl` and the `ynab` commands do not take it. The
lock uses `flock`, so it needs macOS, Linux or a BSD; on other platforms
`walmart` refuses to run.

## 8. Safety model and data

What is written to YNAB: a category and memo on matched transactions; a split
(subtransactions) on matched transactions; and a flag on a matched transaction
that needs a manual split. Every write is an update to a transaction your bank
imported. It never creates a transaction (the YNAB client has no create
method), never deletes one, never approves one, and never changes an imported
transaction's account, date, amount, payee or cleared state. No request leaves
with a split that does not sum exactly to its parent; the check is local, before
sending.

Idempotency has two layers: the SQLite record of each processed charge, and the
`[itemize:...]` marker in the memo. A charge is recorded only after the YNAB
write succeeded. If recording fails, the marker still prevents a duplicate: a
categorized, split or flagged transaction carries it, so it is hidden from
matching even without the database row.

Known gaps:

- Ambiguous write timeouts: the YNAB client gives up after 30 seconds, but a
  PUT can time out after YNAB applied it. The charge is then reported `failed`
  and not recorded; the marker the PUT wrote makes a rerun skip it. Check
  `failed` rows that mention a timeout in YNAB.
- `-force` (section 4).

- Database: `database.path` (default `itemize-ynab.db` beside the config file; `*.db` is git-ignored).
  Tables: `ynab_charges` (the idempotency record), `server_knowledge`,
  `ynab_txn_cache`, `ynab_txn_cache_meta`. It runs in WAL mode, so `-wal` and
  `-shm` files appear next to it. Back it up with
  `sqlite3 itemize-ynab.db ".backup backup.db"` or by copying all three files
  while no run is active.
- Deleting the database is safe: markers keep categorized, split and flagged
  transactions from being written again, and the transaction cache is rebuilt
  with one full YNAB fetch.
- Rate limits: YNAB allows 200 requests per hour per token. A run typically
  makes 3 YNAB reads (categories; accounts when accounts are mapped; one
  transactions list) plus 1 write per charge. A rejected in-place split costs
  2 to 3 writes (the split PUT, a memo restore PUT when YNAB ignored the split,
  the flag PUT), and a failed delta fetch costs one extra full
  transactions read. The YNAB client never retries or sleeps. Walmart requests
  are spaced 2 seconds apart, and the Walmart client retries a ledger 429 up to
  3 times with 5s, 10s, 20s backoff.
- YNAB transaction cache: only with an explicit plan UUID in `plan_id`. The
  first run fetches transactions since the start of the window; later runs fetch
  only changes and merge them into the cache. With `last-used` (or any non-UUID
  `plan_id`) the cache is bypassed and every run makes one full read.
- Overlapping runs: serialized by the run lock (section 7).
- Identical charges: see the tie note in section 5.
- Secrets: the YNAB token, Walmart cookies and LLM keys are redacted from logs,
  errors and output. They are never committed; the config holds only `${VAR}`.

## 9. Development

```
cmd/itemize-ynab/          the binary (cmd/spike-walmart: throwaway live spike, never run by tests)
internal/domain/           order, categorizer, allocator, splitter, matcher, memo (pure rules)
internal/application/sync/ orchestrator, writer, transaction source, summary model
internal/adapters/         walmart, chrome (cookie reader), ynab (+ ynabtest fake server), llm (anthropic, openai, llmhttp)
internal/infrastructure/   config, storage (SQLite, migrations), lock (run lock)
internal/cli/              flags, wiring, summary printing, exit codes
docs/                      PRD, ARCHITECTURE, DECISIONS
```

`make check` (vet, lint, `go test ./... -race`) must be clean. Tests use `httptest`
and fakes only: never a real YNAB plan, never live Walmart or LLM calls. See
`AGENTS.md` for the conventions (TDD, money as integer cents or milliunits,
slog levels, commit format).

Credit: the design is based on eshaffer321/itemize, which has no license, so no
code was copied (clean reimplementation). The Walmart data layer is
eshaffer321/walmart-client-go v2.

## License

MIT. See [LICENSE](LICENSE).
