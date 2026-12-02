# 0002. Command permissions: groups, denies, and the most specific allow-list

- **Status:** Accepted
- **Date:** 2026-11-05
- **PLAN task:** 3.11

## Context

Server admins asked to limit who may control the music (SPEC §8, previously a non-goal in §4). Discord's
own per-command permissions (Integrations settings) can't target button clicks or menus, and can't
group commands, so Orpheus checks rules itself. Rules must be simple to explain in one ephemeral
reply, and must never lock out the people who manage the bot.

## Options considered

1. **Discord's integration permissions only.** No code, but buttons and menus (now-playing Skip,
   "Not this one?", history re-queue) bypass them.
2. **Orpheus rules with a fixed precedence.** Rules are stored per guild and checked on every
   command and acting component. One more table and a check at the two listeners.

## Decision

Option 2. A rule names a command (`play`, `pause`, `resume`, `skip`, `stop`, `queue view`, `queue change`,
`shuffle`, `loop`, `history`) or a group (`controls` = pause/resume/skip/stop/loop, `queue` = queue view and
queue change, `all`), and is one of: allow a role, deny a role, deny a
user. For a member using a command:

1. Administrator or Manage Server: always allowed. `/settings` needs one of them.
2. A user deny in the command, its group, or `all`: refused.
3. A role deny there for any of the member's roles: refused (a deny beats an allow).
4. Otherwise the most specific scope with an allow-list (command, then its groups, then `all`) decides:
   the member needs one of its roles. With no allow-list anywhere, allowed.

The guild id counts as the `@everyone` role. Buttons and menus count as the command they act as
(now-playing buttons as their control; picks, "Not this one?", and history re-queue as `play`);
page buttons are not checked. If the rules can't be read, the command is allowed.

## Consequences

- Admins can't lock themselves out, and a database error never blocks playback.
- `/queue show` is `queue view`; `/queue move|swap|remove|clear` and `/shuffle` are `queue change`
  (6.4). Scopes follow the group chain, so `/shuffle` checks `shuffle`, `queue change`, `queue`, `all`.
  `queue` became the group over both, so rules saved before the split keep their meaning. To let
  everyone view while limiting changes: `queue view` allow @everyone plus `queue` allow the DJ role.
  `/shuffle` reorders the queue, so it sits under `queue change`; `/loop` is a playback mode, so it
  joins `controls`. Both were unreleased when grouped, so no saved rule changed meaning.
- Adding a command means deciding its group in `internal/bot/perms.go` `groups` and adding it to the
  `/settings permissions` command choices (3.11b).
