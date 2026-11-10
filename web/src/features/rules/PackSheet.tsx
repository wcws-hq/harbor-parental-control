import { useMemo, useState } from "react";
import { ArrowCounterClockwise, Plus, X } from "@phosphor-icons/react";
import { api } from "../../api/client";
import type { KeywordPack } from "../../api/types";
import { useKeywordPackWords, useKeywordPacks } from "../../lib/data";
import { setCache } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import { Button, IconButton } from "../../ui/Button";
import { TextField } from "../../ui/Controls";
import { ErrorState, SkeletonRows } from "../../ui/Layout";
import { Sheet } from "../../ui/Sheet";
import "./rules.css";

const MIN_LEN = 2;
const MAX_LEN = 80;

function Body({ pack }: { pack: KeywordPack }) {
  const [search, setSearch] = useState("");
  const [draft, setDraft] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const words = useMemo(() => pack.words ?? [], [pack.words]);
  const edited = pack.added.length + pack.removed.length;

  const q = search.trim().toLowerCase();
  const shown = useMemo(() => (q ? words.filter((w) => w.includes(q)) : words), [words, q]);
  const shownRemoved = useMemo(() => (q ? pack.removed.filter((w) => w.includes(q)) : pack.removed), [pack.removed, q]);
  const added = useMemo(() => new Set(pack.added), [pack.added]);

  const apply = (row: KeywordPack) => {
    setCache<KeywordPack[]>("keywordPacks:words", (list) => list?.map((p) => (p.id === row.id ? row : p)));
    const light: KeywordPack = { ...row };
    delete light.words;
    setCache<KeywordPack[]>("keywordPacks", (list) => list?.map((p) => (p.id === row.id ? light : p)));
  };

  const run = async (task: () => Promise<KeywordPack>): Promise<boolean> => {
    setBusy(true);
    setError(null);
    try {
      apply(await task());
      return true;
    } catch (err) {
      setError(errorText(err));
      return false;
    } finally {
      setBusy(false);
    }
  };

  const save = (nextAdded: string[], nextRemoved: string[]) => run(() => api.saveKeywordPack(pack.id, { added: nextAdded, removed: nextRemoved }));

  const add = async () => {
    const word = draft.trim().toLowerCase().replace(/\s+/g, " ");
    if (!word) return;
    if (word.length < MIN_LEN) return setError(`A word needs at least ${MIN_LEN} letters.`);
    if (word.length > MAX_LEN) return setError(`A word can be at most ${MAX_LEN} characters.`);
    if (words.includes(word)) return setError(`"${word}" is already in this list.`);
    const ok = pack.removed.includes(word)
      ? await save(pack.added, pack.removed.filter((w) => w !== word))
      : await save([...pack.added, word], pack.removed);
    if (ok) setDraft("");
  };

  const remove = (word: string) => (added.has(word) ? save(pack.added.filter((w) => w !== word), pack.removed) : save(pack.added, [...pack.removed, word]));

  const reset = async () => {
    if (await run(() => api.resetKeywordPack(pack.id))) toast.show(`${pack.label} is back to the built-in words`);
  };

  return (
    <>
      <p className="caption">{pack.description}</p>
      <p className="caption pack-counts">
        <span className="mono">{pack.count.toLocaleString()}</span> {pack.count === 1 ? "word" : "words"} in this list
        {edited > 0 && (
          <>
            {" "}
            with <span className="mono">{pack.added.length}</span> added and <span className="mono">{pack.removed.length}</span> removed
          </>
        )}
        . Changes apply to every child.
      </p>

      <form
        className="chip-add"
        onSubmit={(e) => {
          e.preventDefault();
          void add();
        }}
      >
        <TextField
          label="Add a word or phrase"
          placeholder="Word or phrase"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          maxLength={MAX_LEN}
          value={draft}
          onChange={(v) => {
            setDraft(v);
            setError(null);
          }}
        />
        <Button type="submit" variant="secondary" className="pack-add" icon={<Plus size={18} />} loading={busy} disabled={!draft.trim()}>
          Add
        </Button>
      </form>
      {error && (
        <p className="field-error" role="alert">
          {error}
        </p>
      )}

      <TextField label="Search this list" type="search" placeholder="Search words" autoCapitalize="none" autoCorrect="off" spellCheck={false} value={search} onChange={setSearch} />

      <section className="rules-sheet-section" aria-label="Words in this list">
        {shown.length === 0 ? (
          <p className="caption">{q ? "No words match your search." : "This list has no words."}</p>
        ) : (
          <ul className="pack-words">
            {shown.map((word) => (
              <li key={word} className="pack-word">
                <span className="pack-word-text">{word}</span>
                {added.has(word) && <span className="rules-tag rules-tag-live">Added</span>}
                <IconButton label={`Remove ${word}`} disabled={busy} onClick={() => void remove(word)}>
                  <X size={16} />
                </IconButton>
              </li>
            ))}
          </ul>
        )}
      </section>

      {shownRemoved.length > 0 && (
        <section className="rules-sheet-section" aria-labelledby="pack-removed">
          <h3 className="group-title" id="pack-removed">
            Removed by you
          </h3>
          <ul className="pack-words">
            {shownRemoved.map((word) => (
              <li key={word} className="pack-word pack-word-removed">
                <span className="pack-word-text">{word}</span>
                <IconButton label={`Put back ${word}`} disabled={busy} onClick={() => void save(pack.added, pack.removed.filter((w) => w !== word))}>
                  <ArrowCounterClockwise size={16} />
                </IconButton>
              </li>
            ))}
          </ul>
        </section>
      )}

      <div className="rules-sheet-section">
        <Button icon={<ArrowCounterClockwise size={18} />} disabled={edited === 0 || busy} onClick={() => void reset()}>
          Reset to defaults
        </Button>
        {edited === 0 && <p className="caption">You have not changed this list.</p>}
      </div>
    </>
  );
}

function Content({ packId }: { packId: string }) {
  const list = useKeywordPackWords(true);
  const light = useKeywordPacks().data?.find((p) => p.id === packId);
  const pack = list.data?.find((p) => p.id === packId);
  if (list.error && !pack) return <ErrorState compact error={list.error} onRetry={() => void list.reload()} />;
  if (!pack) return <SkeletonRows count={4} />;
  return <Body key={packId} pack={light ? { ...pack, count: light.count, added: light.added, removed: light.removed } : pack} />;
}

export function PackSheet({ open, packId, onClose }: { open: boolean; packId: string | null; onClose: () => void }) {
  const title = useKeywordPacks().data?.find((p) => p.id === packId)?.label ?? "Word list";
  return (
    <Sheet open={open} onClose={onClose} title={title}>
      {packId && <Content packId={packId} />}
    </Sheet>
  );
}
