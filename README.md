# Super cm Bot

[![.github/workflows/go-ci.yml](https://github.com/denis7c9/super_cm_bot/actions/workflows/go-ci.yml/badge.svg)](https://github.com/denis7c9/super_cm_bot/actions/workflows/go-ci.yml)

Bot only for fun.

## Install

1. Clone the repo:
```sh
git clone https://github.com/denis7c9/super_cm_bot.git
cd super_cm_bot
```

2. Install dependencies
```sh
go get github.com/mattn/go-sqlite3
go mod download
```

3. Create a `.env` file based on `.env_example` and add the following:
```sh
cp .env_example .env
# Open .env and add BOT_TOKEN, SPECIFIC_CHAT_ID and GEMINI_API_KEY
# ENVIRONMENT defaults to production; use development for local testing
```

To configure reserve Gemini credentials, set `GEMINI_API_KEYS=primary_key,reserve_key`
in `.env`. A populated list takes precedence over `GEMINI_API_KEY`. When a key
hits a daily quota, the bot tries the next key for that model. Keys from the same
Google Cloud project share the quota.

## Run

1. Run the bot:
```sh
go run .
```

## Automation testing

1. Run tests:
```sh
go test -timeout=60s -count=1 ./...
```

## Manual testing

1. Go to [@BotFather](https://t.me/BotFather)
2. Create test bot
3. Create test group
4. Add test bot to test group
5. Get group_id https://stackoverflow.com/questions/32423837/telegram-bot-how-to-get-a-group-chat-id
6. Put `.env` and set `ENVIRONMENT=development` to use a 4-second command cooldown. Optionally set `DEV_FAKE_USERS=5` to create five test participants on startup, and `DEV_USER_ID=<your telegram id>` (optionally `DEV_USER_NAME`) to register your own account at startup, and `DEV_RESET_DB=true` to wipe the database on start (turn it off after one run)
7. Run the bot

## Usage

The bot supports the following commands:
- `/pen`           - register and spin
- `/giga`          - choose a gigachat from members
- `/unhandsome`    - choose an unhandsome member
- `/toplength`     - show the top 10 by pen length
- `/topgiga`       - show the top 10 gigachats
- `/topunhandsome` - show the top 10 unhandsome members
- `/memory`        - show what AI remembers about you in this chat
- `/forgetme`      - delete what AI remembers about you in this chat

A `/pen` spin can swap your entire length with a random active player in the same chat.
At 5 cm, the odds are about 0.9% for a swap and 1% for a reset. Only your cooldown
restarts. If nobody else is active, you get a regular spin instead.

## Pre-generated game jokes

When a Gemini API key is configured, a background job replenishes a SQLite cache of
short Russian punchlines for `/pen`, `/giga`, and `/unh` (including scheduled/auto runs)
once per day at 00:01 `Asia/Yekaterinburg` (with startup catch-up for missed days and no
duplicate spend after restarts):

- Each set contains up to 22 jokes across 9 outcome categories. Background generation
  processes sets sequentially. Each distinct configured model gets at most one HTTP
  attempt per set, with its own timeout and no retries across API keys. After a set
  is saved, the next set in the same pass starts with the successful model. Regular
  chat keeps its own model order.
- The pass stops after three consecutive generation failures, including the shared set.
  A set counts as one failure if all models time out or return unusable responses,
  including invalid JSON and batches with no valid jokes. A successful fallback resets
  the count. An explicit safety block ends the current set immediately.
- If any sets failed with retryable errors during the day's main pass (timeouts, 5xx,
  invalid JSON, empty responses, or save failures — including after a late startup, and
  not when stopped by a daily 429), one persisted catch-up pass is scheduled 3 hours
  later within the same Yekaterinburg day. It retries **only** those failed today
  attempts of the shared and personal sets (never unattempted players, already-succeeded
  even if consumed sets, safety blocks, 429 stops, `/forgetme`-invalidated players, or
  yesterday's attempts). The schedule, start, and completion are persisted in SQLite
  (`game_joke_retry_passes` + retry columns on `game_joke_state`, migration 13), and each
  set's retry claim checks eligibility and `forget_version` atomically before calling the
  API. Restarts before the due time do not shift it; if paused by a temporary 429 (or
  interrupted before completing), it resumes that same catch-up pass only for the
  remaining eligible failures (including across restarts), without repeating
  already-claimed sets or moving on to unattempted players, while still honoring the 429
  limits, 3-error stop, cancellation, and day boundary. New-player refills do not multiply
  retries.
- The first HTTP 429 pauses the pass. On a daily 429, background generation stays paused
  until the next Yekaterinburg day; on a temporary 429, it honors `RetryInfo` (or a 5-minute
  default cooldown) and resumes remaining unattempted players up to 2 times per day
  (including after a restart inside the pause).
- Daily cap is up to 20 active players per day (plus 1 shared set), enforced across
  restarts. In larger chats, active players rotate fairly by oldest attempt date so no
  player is permanently skipped.
- Personal sets use only the player's name, current size, reliable `/giga`/`/unh` counts,
  date/season/holiday, and 2–3 random facts saved strictly for that user ID in that chat;
  the shared chat set uses no personal data.
- On every game command, Go formats all numbers, signs, player mentions, sizes, swap
  details, and holiday labels locally with zero LLM wait. Lookup priority is: personal
  joke for the actual target player → shared chat joke → built-in hardcoded phrases.
- Jokes are consumed once atomically and expire at the end of the current Yekaterinburg
  day (`00:00` next day) so date/holiday references never leak into the next day.
- Style examples in the prompt are treated strictly as tone references: copies (ignoring
  case, `ё`/`е`, punctuation, emoji, and stretched letters), obvious category
  contradictions (e.g., loss/consolation lines under gains or growth claims under losses),
  and phrases duplicated between the chat's shared and personal sets on the same day are
  dropped individually without discarding valid lines or spending extra regeneration calls.
- When a new player registers in the target chat after today's pass (via `/pen`, `/giga`,
  `/unh`, or a regular chat message), their personal set is queued in the background
  without blocking the command handler or holding the game mutex, reusing the same daily
  cap (20 players), one-attempt-per-day rule, 429 pauses, and `/forgetme` protection.
- `/forgetme` deletes the user's cached personal jokes and invalidates any in-flight
  generation started earlier. Personal jokes sent to chat are redacted from logs and
  stored in short-term memory only as depersonalized game outcomes (keeping `message_id`
  for reactions).
- Without an API key or on upstream errors, the game seamlessly falls back to built-in phrases.

## Holidays

On holidays `/pen` and `/giga` results are multiplied by 1-5 (in 2 of 3 cases) and the
`/pen` reply, `/giga`, `/unh` and AI greetings get a holiday flavour using the
`Asia/Yekaterinburg` day boundary (eve uses «С наступающим…» before midnight, the holiday
itself uses «С наступившим…» from midnight):

| Holiday | Dates | `/pen` label |
|---|---|---|
| Christmas | 24-25 December | рождественский сайз |
| Orthodox Christmas | 6-7 January | православный рождественский сайз |
| New Year | 31 December - 10 January (except Orthodox Christmas) | новогодний сайз |
| Old New Year | 13-14 January | старо-новогодний сайз |
| Chinese New Year | the eve, the day itself and 6 more days | драконий сайз |

Chinese New Year follows the lunar calendar, so its dates are listed by hand in
`internal/holiday/holiday.go` (2026-2030). When the current year is missing, the bot asks in
`SPECIFIC_CHAT_ID` on 14 January (a week before the earliest possible date) when to
celebrate it, once per year.

## Private chat

The bot works only in `SPECIFIC_CHAT_ID`. To any message in a private chat it replies with a stub
saying so ("Эй чел, этот бот работает только в конкретном секретном чате, давай удачи 🍌").

## Reminders

Tag the bot (or reply to it) in `SPECIFIC_CHAT_ID` to schedule a reminder, e.g.
`@bot напомни плиз калик 20 декабря в 20:00`. All dates and times use Yekaterinburg time
(`Asia/Yekaterinburg`, UTC+5):

- By default the bot reminds 6 hours before the event (if less than 6 hours remain, 1 hour before or at the event time).
- If only a date without a time is provided, the bot asks `"Эй, во сколько напомнить?"`.
- Use `/reminders` to list active reminders and `/delreminder <id>` to cancel one.

## Administrative

To check update version every hour, add the following cron job:

```sh
0 * * * * cd /root/apps/super_cm_bot && scripts/restart_bot.sh
```

To build new version, run command:
```sh
./scripts/build.sh
```

## License

[LICENSE](LICENSE)

## Release

A release is a tag `vX.Y.Z` on `master` plus a GitHub Release with the `bot` binary (linux/amd64, built by CI) and `bot.sha256` attached. Release notes are generated by GitHub (excluding Dependabot via `.github/release.yml`).

- Merge/push to `master`: after a green Go CI run, the Release workflow automatically cuts the next release (`v1.0.0` initially, then a patch bump unless tagged manually), or
- `git tag vX.Y.Z && git push origin vX.Y.Z`, or
- Actions → Release → Run workflow (choose minor/patch/major; the version is computed from the last tag).

The release is refused unless the latest Go CI run on that commit is green.

Deploy: `scripts/restart_bot.sh` (cron) downloads `bot` from `releases/latest`, verifies it against `bot.sha256` and restarts the bot only when the checksum differs from the installed binary. A plain push to `master` deploys nothing.

When a release binary starts, the bot announces its tag in `SPECIFIC_CHAT_ID` once. The database tracks sent announcements across restarts.

Before the first release-based deploy, update `scripts/restart_bot.sh` on the server manually (`git pull` or copy the file), because cron runs the local copy of the script.
