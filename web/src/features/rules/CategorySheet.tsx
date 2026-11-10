import { useState } from "react";
import { ArrowCounterClockwise, DownloadSimple } from "@phosphor-icons/react";
import { api } from "../../api/client";
import type { CategoryInfo, CategoryPreset } from "../../api/types";
import { useQuery, invalidate } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import { Button } from "../../ui/Button";
import { TextField } from "../../ui/Controls";
import { ErrorState, SkeletonRows } from "../../ui/Layout";
import { Sheet } from "../../ui/Sheet";
import "./rules.css";

interface Props {
  open: boolean;
  category: CategoryInfo | undefined;
  onClose: () => void;
}

function Body({ category, onClose }: { category: CategoryInfo; onClose: () => void }) {
  const presets = useQuery<CategoryPreset[]>("categories:presets", api.categoryPresets);
  const [url, setUrl] = useState("");
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const run = async (id: string, task: () => Promise<CategoryInfo>, done: (c: CategoryInfo) => string) => {
    setBusy(id);
    setError(null);
    try {
      const updated = await task();
      invalidate("categories");
      toast.show(done(updated));
      onClose();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(null);
    }
  };

  const importFrom = (id: string, source: string) =>
    run(id, () => api.importCategory(category.name, source), (c) => `Imported ${c.count.toLocaleString()} sites into ${c.label}`);

  const mine = (presets.data ?? []).filter((p) => p.category === category.name);

  return (
    <>
      <p className="caption">
        {category.source === "imported" ? "Using an imported list" : "Using the built-in list"} with{" "}
        <span className="mono">{category.count.toLocaleString()}</span> sites.
      </p>

      <section className="rules-sheet-section" aria-labelledby="rules-presets">
        <h3 className="group-title" id="rules-presets">
          One-tap lists
        </h3>
        {presets.loading && <SkeletonRows count={2} />}
        {presets.error && <ErrorState compact error={presets.error} onRetry={() => void presets.reload()} />}
        {presets.data && mine.length === 0 && <p className="caption">No ready-made lists for this category. Paste a link below.</p>}
        {mine.length > 0 && (
          <ul className="rules-presets">
            {mine.map((p) => (
              <li key={p.url} className="row">
                <span className="row-main">
                  <span className="row-title">{p.label}</span>
                  <span className="row-detail">{p.description}</span>
                </span>
                <Button size="sm" icon={<DownloadSimple size={16} />} loading={busy === p.url} disabled={busy !== null} onClick={() => void importFrom(p.url, p.url)}>
                  Import
                </Button>
              </li>
            ))}
          </ul>
        )}
      </section>

      <form
        className="rules-sheet-section"
        onSubmit={(e) => {
          e.preventDefault();
          if (url.trim()) void importFrom("custom", url.trim());
        }}
      >
        <TextField
          label="Custom list link"
          hint="A web address of a plain text list with one domain per line."
          type="url"
          inputMode="url"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          placeholder="https://example.com/list.txt"
          value={url}
          onChange={(v) => {
            setUrl(v);
            setError(null);
          }}
        />
        <Button type="submit" variant="primary" loading={busy === "custom"} disabled={!url.trim() || busy !== null}>
          Import from link
        </Button>
      </form>

      {error && (
        <p className="field-error" role="alert">
          {error}
        </p>
      )}

      <div className="rules-sheet-section">
        <Button
          icon={<ArrowCounterClockwise size={18} />}
          loading={busy === "reset"}
          disabled={category.source !== "imported" || busy !== null}
          onClick={() => void run("reset", () => api.resetCategory(category.name), (c) => `${c.label} is back to the built-in list`)}
        >
          Reset to built-in
        </Button>
        {category.source !== "imported" && <p className="caption">Nothing has been imported into this category.</p>}
      </div>
    </>
  );
}

export function CategorySheet({ open, category, onClose }: Props) {
  return (
    <Sheet open={open} onClose={onClose} title={category ? `Update ${category.label}` : "Update list"}>
      {category && <Body category={category} onClose={onClose} />}
    </Sheet>
  );
}
