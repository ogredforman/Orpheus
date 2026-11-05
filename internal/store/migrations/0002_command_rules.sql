-- Per-guild command permission rules (SPEC §6.1, ADR 0002). command is a command or group name;
-- kind is allow_role, deny_role, or deny_user; target_id is the role or user id.
CREATE TABLE command_rules (
    guild_id  INTEGER NOT NULL,
    command   TEXT    NOT NULL,
    kind      TEXT    NOT NULL,
    target_id INTEGER NOT NULL,
    PRIMARY KEY (guild_id, command, kind, target_id)
);
