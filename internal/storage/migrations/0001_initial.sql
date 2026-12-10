-- The schema as it stood before numbered migrations. Every statement is
-- idempotent so databases created by the earlier startup code adopt it.

CREATE SCHEMA IF NOT EXISTS eanation;
CREATE TABLE IF NOT EXISTS eanation.accounts (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	name text NOT NULL,
	password_hash text NOT NULL,
	mail text NOT NULL,
	loc text NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS accounts_name_unique ON eanation.accounts (lower(name));
CREATE UNIQUE INDEX IF NOT EXISTS accounts_mail_unique ON eanation.accounts (lower(mail)) WHERE mail <> '';
CREATE TABLE IF NOT EXISTS eanation.personas (
	account_id bigint NOT NULL REFERENCES eanation.accounts (id),
	name text PRIMARY KEY
);
ALTER TABLE eanation.personas ADD COLUMN IF NOT EXISTS id integer GENERATED ALWAYS AS IDENTITY;
ALTER TABLE eanation.personas ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
CREATE UNIQUE INDEX IF NOT EXISTS personas_id_unique ON eanation.personas (id);
CREATE UNIQUE INDEX IF NOT EXISTS personas_name_unique ON eanation.personas (lower(name));
CREATE INDEX IF NOT EXISTS personas_account ON eanation.personas (account_id);
CREATE TABLE IF NOT EXISTS eanation.buddies (
	title text NOT NULL, a text NOT NULL REFERENCES eanation.personas(name),
	b text NOT NULL REFERENCES eanation.personas(name), inviter text NOT NULL,
	accepted boolean NOT NULL DEFAULT false, PRIMARY KEY (title, a, b)
);
UPDATE eanation.buddies SET accepted=true WHERE title='nascar04' AND NOT accepted;
CREATE TABLE IF NOT EXISTS eanation.ignored (
	title text NOT NULL, owner text NOT NULL REFERENCES eanation.personas(name),
	target text NOT NULL REFERENCES eanation.personas(name), PRIMARY KEY (title, owner, target)
);
CREATE TABLE IF NOT EXISTS eanation.mailbox (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	title text NOT NULL, sender text NOT NULL REFERENCES eanation.personas(name),
	recipient text NOT NULL REFERENCES eanation.personas(name),
	kind text NOT NULL, body bytea NOT NULL, sent_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE eanation.mailbox ADD COLUMN IF NOT EXISTS delivered_at timestamptz;
CREATE INDEX IF NOT EXISTS mailbox_recipient ON eanation.mailbox (title, recipient, id);
CREATE TABLE IF NOT EXISTS eanation.race_receipts (
	title text NOT NULL, race_id text NOT NULL, fingerprint text NOT NULL,
	PRIMARY KEY (title, race_id), UNIQUE (title, fingerprint)
);
CREATE TABLE IF NOT EXISTS eanation.race_stats (
	title text NOT NULL, persona text NOT NULL REFERENCES eanation.personas(name),
	totals jsonb NOT NULL, PRIMARY KEY (title, persona)
);
CREATE TABLE IF NOT EXISTS eanation.race_details (
	title text NOT NULL, race_id text NOT NULL, track_id integer, report jsonb NOT NULL,
	PRIMARY KEY (title,race_id), FOREIGN KEY (title,race_id) REFERENCES eanation.race_receipts(title,race_id)
);
CREATE INDEX IF NOT EXISTS race_details_track ON eanation.race_details (title,track_id) WHERE track_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS eanation.account_profile (
	account_id bigint PRIMARY KEY REFERENCES eanation.accounts(id), details jsonb NOT NULL
);
CREATE TABLE IF NOT EXISTS eanation.player_stats (
	title text NOT NULL, persona_id integer NOT NULL REFERENCES eanation.personas(id),
	stat_key text NOT NULL, value numeric(28,4) NOT NULL, text text NOT NULL DEFAULT '',
	PRIMARY KEY (title, persona_id, stat_key)
);
CREATE INDEX IF NOT EXISTS player_stats_board ON eanation.player_stats (title, stat_key, value DESC);
CREATE TABLE IF NOT EXISTS eanation.player_reports (
	title text NOT NULL, reporter bigint NOT NULL REFERENCES eanation.accounts(id),
	source text NOT NULL REFERENCES eanation.personas(name), target text NOT NULL REFERENCES eanation.personas(name),
	reported_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (title,target,reporter)
);
CREATE TABLE IF NOT EXISTS eanation.account_recovery (
	account_id bigint PRIMARY KEY REFERENCES eanation.accounts(id), requested_at timestamptz NOT NULL,
	password_hash text, expires_at timestamptz
);

-- TimeSplitters: Future Perfect content, statistics and stat receipts.
CREATE TABLE IF NOT EXISTS eanation.tsfp_maps (
	id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	owner integer NOT NULL REFERENCES eanation.personas(id),
	name_key text NOT NULL UNIQUE,
	digest bytea NOT NULL UNIQUE,
	content bytea NOT NULL,
	metadata jsonb NOT NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	downloads integer NOT NULL DEFAULT 0,
	rating_sum integer NOT NULL DEFAULT 0,
	reviews integer NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS eanation.tsfp_map_reviews (
	map_id integer NOT NULL REFERENCES eanation.tsfp_maps(id) ON DELETE CASCADE,
	voter integer NOT NULL REFERENCES eanation.personas(id),
	rating integer NOT NULL CHECK (rating BETWEEN 0 AND 5),
	PRIMARY KEY (map_id,voter)
);
CREATE TABLE IF NOT EXISTS eanation.tsfp_feedback (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	reporter integer NOT NULL REFERENCES eanation.personas(id),
	target_type integer NOT NULL CHECK (target_type IN (1,3)),
	target integer NOT NULL,
	reason integer NOT NULL,
	detail text NOT NULL,
	message text NOT NULL,
	created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS eanation.tsfp_stats (
	persona integer NOT NULL REFERENCES eanation.personas(id),
	key text NOT NULL,
	value numeric(28,4) NOT NULL,
	detail text NOT NULL DEFAULT '',
	PRIMARY KEY (persona,key)
);
CREATE INDEX IF NOT EXISTS tsfp_stats_rank ON eanation.tsfp_stats (key,value DESC);
CREATE TABLE IF NOT EXISTS eanation.tsfp_stat_receipts (
	connection text NOT NULL,
	code bigint NOT NULL,
	digest bytea NOT NULL,
	received_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (connection,code,digest)
);
CREATE INDEX IF NOT EXISTS tsfp_stat_receipts_expiry ON eanation.tsfp_stat_receipts (received_at);
