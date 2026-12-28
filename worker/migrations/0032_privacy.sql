-- Which version of the privacy notice a person has confirmed having read, and when (design section 113).
ALTER TABLE accounts ADD COLUMN privacy_version INTEGER;
ALTER TABLE accounts ADD COLUMN privacy_at INTEGER;
