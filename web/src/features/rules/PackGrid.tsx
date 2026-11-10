import { useState } from "react";
import { CaretRight } from "@phosphor-icons/react";
import type { KeywordPack, PackMode, Profile } from "../../api/types";
import { useKeywordPacks } from "../../lib/data";
import { Segmented } from "../../ui/Controls";
import { ErrorState } from "../../ui/Layout";
import { PackSheet } from "./PackSheet";
import { Tile, TileSkeleton } from "./Tile";
import "./rules.css";

const OFF = { value: "off" as const, label: "Off" };
const ALERT = { value: "alert" as const, label: "Alert" };
const BLOCK = { value: "block" as const, label: "Block" };

function effect(mode: PackMode, name: string): string {
  switch (mode) {
    case "off":
      return `Not used for ${name}.`;
    case "alert":
      return "Searches go through and you get an alert.";
    case "block":
      return "Searches are blocked and you get an alert.";
  }
}

export function PackSkeleton() {
  return <TileSkeleton label="Loading word packs" count={4} withBody />;
}

export function PackGrid({ profile, onChange }: { profile: Profile; onChange: (change: (p: Profile) => Profile) => void }) {
  const packs = useKeywordPacks();
  const [activeId, setActiveId] = useState<string | null>(null);

  if (packs.loading) return <PackSkeleton />;
  if (packs.error) return <ErrorState error={packs.error} onRetry={() => void packs.reload()} />;
  const list: KeywordPack[] = packs.data ?? [];
  if (list.length === 0) return <p className="rules-empty caption">There are no word packs on the server yet.</p>;

  const setMode = (id: string, mode: PackMode) => onChange((p) => ({ ...p, keywordPacks: { ...p.keywordPacks, [id]: mode } }));

  return (
    <>
      <ul className="tile-grid tile-grid-wide">
        {list.map((pack, i) => {
          const mode = profile.keywordPacks[pack.id] ?? pack.defaultMode;
          const edited = pack.added.length + pack.removed.length;
          return (
            <Tile
              key={pack.id}
              index={i}
              tone={mode === "off" ? undefined : mode}
              dim={mode === "off"}
              title={
                <button type="button" className="pack-name" aria-label={`${pack.label}, ${pack.count} words. Open the word list`} onClick={() => setActiveId(pack.id)}>
                  <span className="tile-name">{pack.label}</span>
                  <CaretRight size={14} aria-hidden />
                </button>
              }
              meta={
                <>
                  <span className="mono">{pack.count.toLocaleString()}</span> {pack.count === 1 ? "word" : "words"}
                  {edited > 0 && <> &middot; Edited</>}
                </>
              }
              state={edited > 0 ? "imported" : "none"}
              body={
                <>
                  <p className="caption pack-desc" title={pack.description}>{pack.description}</p>
                  <p className="caption pack-effect">{effect(mode, profile.name)}</p>
                </>
              }
              control={
                <Segmented
                  label={`${pack.label} for ${profile.name}`}
                  value={mode}
                  options={pack.alertOnly ? [OFF, ALERT] : [OFF, ALERT, BLOCK]}
                  onChange={(next) => setMode(pack.id, next)}
                />
              }
            />
          );
        })}
      </ul>
      <PackSheet open={activeId !== null} packId={activeId} onClose={() => setActiveId(null)} />
    </>
  );
}
