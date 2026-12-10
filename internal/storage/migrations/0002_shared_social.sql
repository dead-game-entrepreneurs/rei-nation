-- Friends and blocks are shared by every title, like accounts and personas
-- (docs/architecture.md#shared-accounts). Per-title rows merge; no account or
-- persona changes. Mail stays per title because its body is title-encoded.

-- A block in any title applies everywhere.
DELETE FROM eanation.ignored i USING eanation.ignored j
	WHERE i.owner = j.owner AND i.target = j.target AND i.title > j.title;
ALTER TABLE eanation.ignored DROP COLUMN title;
ALTER TABLE eanation.ignored ADD PRIMARY KEY (owner, target);

-- Blocking removes a friendship and the pair's mail, so a pair blocked in one
-- title keeps neither in any title.
DELETE FROM eanation.buddies b USING eanation.ignored i
	WHERE (i.owner = b.a AND i.target = b.b) OR (i.owner = b.b AND i.target = b.a);
DELETE FROM eanation.mailbox m USING eanation.ignored i
	WHERE (i.owner = m.sender AND i.target = m.recipient) OR (i.owner = m.recipient AND i.target = m.sender);

-- One row per pair. Accepted in any title, or requested by both sides in
-- different titles, is a friendship; otherwise the request stays pending.
CREATE TEMPORARY TABLE merged_buddies ON COMMIT DROP AS
	SELECT a, b,
		bool_or(accepted) OR count(DISTINCT inviter) FILTER (WHERE NOT accepted) > 1 AS accepted,
		coalesce(min(inviter) FILTER (WHERE accepted), min(inviter)) AS inviter
	FROM eanation.buddies GROUP BY a, b;
DELETE FROM eanation.buddies;
ALTER TABLE eanation.buddies DROP COLUMN title;
ALTER TABLE eanation.buddies ADD PRIMARY KEY (a, b);
INSERT INTO eanation.buddies (a, b, inviter, accepted)
	SELECT a, b, inviter, accepted FROM merged_buddies;
CREATE INDEX buddies_b ON eanation.buddies (b);
