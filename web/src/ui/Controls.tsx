import type { ChangeEvent, CSSProperties, InputHTMLAttributes, KeyboardEvent, ReactNode, Ref } from "react";
import { useId, useState } from "react";
import { Minus, Plus, X } from "@phosphor-icons/react";
import { Button } from "./Button";

export function Switch({ checked, onChange, label, disabled }: { checked: boolean; onChange: (next: boolean) => void; label: string; disabled?: boolean }) {
  return (
    <button type="button" role="switch" aria-checked={checked} aria-label={label} disabled={disabled} className="switch" onClick={() => onChange(!checked)}>
      <span className="switch-knob" />
    </button>
  );
}

interface SegmentOption<T extends string> {
  value: T;
  label: string;
  icon?: ReactNode;
}

export function Segmented<T extends string>({ value, options, onChange, label }: { value: T; options: SegmentOption<T>[]; onChange: (v: T) => void; label: string }) {
  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== "ArrowRight" && e.key !== "ArrowLeft") return;
    const i = options.findIndex((o) => o.value === value);
    const next = options[(i + (e.key === "ArrowRight" ? 1 : options.length - 1)) % options.length];
    if (next) onChange(next.value);
  };
  return (
    <div className="segmented" role="radiogroup" aria-label={label} onKeyDown={onKey} style={{ gridTemplateColumns: `repeat(${options.length}, 1fr)`, "--n": options.length, "--i": Math.max(0, options.findIndex((o) => o.value === value)) } as CSSProperties}>
      {options.map((o) => (
        <button key={o.value} type="button" role="radio" aria-checked={o.value === value} tabIndex={o.value === value ? 0 : -1} className="segment" onClick={() => onChange(o.value)}>
          {o.icon}
          {o.label}
        </button>
      ))}
    </div>
  );
}

export function Field({ label, hint, error, children }: { label: string; hint?: string; error?: string | null; children: (id: string, describedBy: string | undefined) => ReactNode }) {
  const id = useId();
  const note = error ? `${id}-err` : hint ? `${id}-hint` : undefined;
  return (
    <div className="field">
      <label className="field-label" htmlFor={id}>
        {label}
      </label>
      {children(id, note)}
      {error ? (
        <p className="field-error" id={`${id}-err`} role="alert">
          {error}
        </p>
      ) : hint ? (
        <p className="field-hint" id={`${id}-hint`}>
          {hint}
        </p>
      ) : null}
    </div>
  );
}

export function TextField({ label, hint, error, value, onChange, ...rest }: { label: string; hint?: string; error?: string | null; value: string; onChange: (v: string) => void; ref?: Ref<HTMLInputElement> } & Omit<InputHTMLAttributes<HTMLInputElement>, "value" | "onChange">) {
  return (
    <Field label={label} hint={hint} error={error}>
      {(id, describedBy) => (
        <input id={id} className="input" value={value} aria-describedby={describedBy} aria-invalid={error ? true : undefined} onChange={(e: ChangeEvent<HTMLInputElement>) => onChange(e.target.value)} {...rest} />
      )}
    </Field>
  );
}

export function Stepper({ value, onChange, min, max, step = 1, format, label }: { value: number; onChange: (v: number) => void; min: number; max: number; step?: number; format: (v: number) => string; label: string }) {
  return (
    <div className="stepper" role="group" aria-label={label}>
      <button type="button" className="stepper-btn" aria-label={`Decrease ${label}`} disabled={value <= min} onClick={() => onChange(Math.max(min, value - step))}>
        <Minus size={16} />
      </button>
      <output className="stepper-value mono" aria-live="polite">
        {format(value)}
      </output>
      <button type="button" className="stepper-btn" aria-label={`Increase ${label}`} disabled={value >= max} onClick={() => onChange(Math.min(max, value + step))}>
        <Plus size={16} />
      </button>
    </div>
  );
}

interface ChipListProps {
  label: string;
  items: string[];
  onChange: (items: string[]) => void;
  placeholder: string;
  /** Returns the cleaned value or null when the input is not acceptable. */
  normalise?: (raw: string) => string | null;
  invalidText?: string;
  mono?: boolean;
  emptyText?: string;
}

export function ChipList({ label, items, onChange, placeholder, normalise, invalidText = "That does not look right.", mono = true, emptyText }: ChipListProps) {
  const [draft, setDraft] = useState("");
  const [error, setError] = useState<string | null>(null);
  const id = useId();

  const add = () => {
    const parts = draft.split(/[\s,]+/).filter(Boolean);
    if (parts.length === 0) return;
    const next = [...items];
    for (const part of parts) {
      const clean = normalise ? normalise(part) : part.trim();
      if (!clean) {
        setError(`"${part}" ${invalidText}`);
        return;
      }
      if (!next.includes(clean)) next.push(clean);
    }
    setError(null);
    setDraft("");
    onChange(next);
  };

  return (
    <div className="chiplist">
      {items.length > 0 ? (
        <ul className="chips" aria-label={label}>
          {items.map((item) => (
            <li key={item} className={`chip ${mono ? "mono" : ""}`}>
              <span className="truncate">{item}</span>
              <button type="button" className="chip-x" aria-label={`Remove ${item}`} onClick={() => onChange(items.filter((i) => i !== item))}>
                <X size={14} />
              </button>
            </li>
          ))}
        </ul>
      ) : (
        emptyText && <p className="caption">{emptyText}</p>
      )}
      <form
        className="chip-add"
        onSubmit={(e) => {
          e.preventDefault();
          add();
        }}
      >
        <label className="sr-only" htmlFor={id}>
          {label}
        </label>
        <input
          id={id}
          className="input"
          value={draft}
          placeholder={placeholder}
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          inputMode={normalise ? "url" : "text"}
          aria-invalid={error ? true : undefined}
          onChange={(e) => {
            setDraft(e.target.value);
            if (error) setError(null);
          }}
        />
        <Button type="submit" variant="secondary" icon={<Plus size={18} />} disabled={!draft.trim()}>
          Add
        </Button>
      </form>
      {error && (
        <p className="field-error" role="alert">
          {error}
        </p>
      )}
    </div>
  );
}
