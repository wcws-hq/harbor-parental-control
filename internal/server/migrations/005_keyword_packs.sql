-- Word packs: curated lists of search words that a child can have off, as an
-- alert or as a block.
--
--   profiles.keyword_packs   JSON object, pack id -> "off" | "alert" | "block".
--                            A pack that is missing counts as its default, so
--                            packs added in later versions need no migration.
--   keyword_pack_edits       what the parent added to or removed from a pack for
--                            the whole household. Built-in words are never copied
--                            here: a new Harbor version brings new words by itself
--                            and the removed words stay removed.
--
-- Nothing is dropped. Existing children get the defaults written out; json_patch
-- lets any choice already in the column win, so a parent's choice is never
-- overwritten.
ALTER TABLE profiles ADD COLUMN keyword_packs TEXT NOT NULL DEFAULT '{}';

UPDATE profiles SET keyword_packs = json_patch(
  '{"sexual":"block","violence":"alert","self-harm":"alert","drugs":"alert","weapons":"alert","hate":"alert","bullying":"alert","strangers":"alert","bypass":"block","gambling":"block"}',
  keyword_packs);

CREATE TABLE keyword_pack_edits (
  pack_id    TEXT PRIMARY KEY,
  added      TEXT NOT NULL DEFAULT '[]',
  removed    TEXT NOT NULL DEFAULT '[]',
  updated_at INTEGER NOT NULL
);
