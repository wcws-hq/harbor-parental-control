import { Segmented } from "../../ui/Controls";
import { PageHeader } from "../../ui/Layout";
import type { ThemePref } from "../../lib/theme";
import { setTheme, useTheme } from "../../lib/theme";
import "./more.css";

const OPTIONS: { value: ThemePref; label: string }[] = [
  { value: "dark", label: "Dark" },
  { value: "light", label: "Light" },
  { value: "system", label: "System" },
];

function Swatch({ scheme, selected }: { scheme: ThemePref; selected: boolean }) {
  const halves = scheme === "system" ? (["light", "dark"] as const) : ([scheme] as const);
  return (
    <span className="more-swatch" data-selected={selected} aria-hidden>
      {halves.map((half) => (
        <span key={half} className="more-swatch-half" data-scheme={half}>
          <span className="more-swatch-bar" />
          <span className="more-swatch-line" />
          <span className="more-swatch-line more-swatch-short" />
        </span>
      ))}
    </span>
  );
}

export function Appearance() {
  const theme = useTheme();
  return (
    <div className="more-screen">
      <PageHeader title="Appearance" backTo="/more" />
      <div className="section-stack">
        <div className="more-appearance">
          <Segmented label="Theme" value={theme} options={OPTIONS} onChange={setTheme} />
          <div className="more-swatches">
            {OPTIONS.map((o) => (
              <Swatch key={o.value} scheme={o.value} selected={o.value === theme} />
            ))}
          </div>
          <p className="caption">System follows the setting on this device and switches by itself at night.</p>
        </div>
      </div>
    </div>
  );
}
