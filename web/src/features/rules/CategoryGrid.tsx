import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import { ArrowsClockwise } from "@phosphor-icons/react";
import type { CategoryInfo, Profile } from "../../api/types";
import { useCategories } from "../../lib/data";
import { Segmented } from "../../ui/Controls";
import { IconButton } from "../../ui/Button";
import { ErrorState } from "../../ui/Layout";
import { CategorySheet } from "./CategorySheet";
import { Tile, TileSkeleton } from "./Tile";
import type { TileState } from "./Tile";
import "./rules.css";

type Stance = "allow" | "ask" | "block";

const OPTIONS: { value: Stance; label: string }[] = [
  { value: "allow", label: "Allow" },
  { value: "ask", label: "Ask" },
  { value: "block", label: "Block" },
];

const POLL_MS = 4000;

function stanceOf(profile: Profile, name: string): Stance {
  if (profile.categories.includes(name)) return "block";
  if (profile.askCategories.includes(name)) return "ask";
  return "allow";
}

function withStance(profile: Profile, name: string, stance: Stance): Profile {
  const without = (list: string[]) => list.filter((c) => c !== name);
  return {
    ...profile,
    categories: stance === "block" ? [...without(profile.categories), name] : without(profile.categories),
    askCategories: stance === "ask" ? [...without(profile.askCategories), name] : without(profile.askCategories),
  };
}

export function CategorySkeleton() {
  return <TileSkeleton label="Loading categories" count={8} />;
}

function metaOf(c: CategoryInfo): { text: ReactNode; state: TileState; title?: string } {
  const count = (
    <>
      <span className="mono">{c.count.toLocaleString()}</span> {c.count === 1 ? "domain" : "domains"}
    </>
  );
  if (c.importing) return { text: <>{count}<span className="tile-meta-tag"> &middot; Updating</span></>, state: "live" };
  if (c.lastError) return { text: <>{count}<span className="tile-meta-tag"> &middot; Update failed</span></>, state: "error", title: `Last update failed: ${c.lastError}` };
  if (c.source === "imported") return { text: <>{count}<span className="tile-meta-tag"> &middot; Imported</span></>, state: "imported" };
  return { text: count, state: "none" };
}

export function CategoryGrid({ profile, onChange }: { profile: Profile; onChange: (change: (p: Profile) => Profile) => void }) {
  const categories = useCategories();
  const [activeName, setActiveName] = useState<string | null>(null);
  const [sheetOpen, setSheetOpen] = useState(false);
  const anyImporting = categories.data?.some((c) => c.importing) ?? false;
  const { reload } = categories;

  useEffect(() => {
    if (!anyImporting) return;
    const timer = window.setTimeout(() => void reload(), POLL_MS);
    return () => window.clearTimeout(timer);
  }, [anyImporting, categories.data, reload]);

  if (categories.loading) return <CategorySkeleton />;
  if (categories.error) return <ErrorState error={categories.error} onRetry={() => void categories.reload()} />;
  const list: CategoryInfo[] = categories.data ?? [];
  if (list.length === 0) return <p className="rules-empty caption">There are no block lists on the server yet.</p>;

  const active = list.find((c) => c.name === activeName);

  return (
    <>
      <ul className="tile-grid">
        {list.map((c, i) => {
          const meta = metaOf(c);
          return (
            <Tile
              key={c.name}
              index={i}
              tooltip={c.description}
              title={<span className="tile-name">{c.label}</span>}
              action={
                <IconButton label={`Update ${c.label} list`} disabled={c.importing} onClick={() => { setActiveName(c.name); setSheetOpen(true); }}>
                  <ArrowsClockwise size={16} />
                </IconButton>
              }
              meta={meta.text}
              state={meta.state}
              metaTitle={meta.title}
              control={<Segmented label={`${c.label} for ${profile.name}`} value={stanceOf(profile, c.name)} options={OPTIONS} onChange={(s) => onChange((p) => withStance(p, c.name, s))} />}
            />
          );
        })}
      </ul>
      <CategorySheet open={sheetOpen} category={active} onClose={() => setSheetOpen(false)} />
    </>
  );
}
