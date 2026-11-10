import type { FormEvent } from "react";
import { useState } from "react";
import { Check } from "@phosphor-icons/react";
import { api } from "../../api/client";
import type { Profile } from "../../api/types";
import { COLOR_KEYS } from "../../api/types";
import { useProfiles } from "../../lib/data";
import { invalidate } from "../../lib/store";
import { errorText } from "../../lib/toast";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { TextField } from "../../ui/Controls";
import { Sheet } from "../../ui/Sheet";
import "./child.css";

interface Props {
  open: boolean;
  onClose: () => void;
  onCreated: (profile: Profile) => void | Promise<void>;
}

export function NewChildSheet({ open, onClose, onCreated }: Props) {
  const profiles = useProfiles();
  const used = new Set((profiles.data ?? []).map((p) => p.color));
  const firstFree = COLOR_KEYS.find((c) => !used.has(c)) ?? COLOR_KEYS[0] ?? "slate";
  const [name, setName] = useState("");
  const [color, setColor] = useState<string>(firstFree);
  const [picked, setPicked] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [wasOpen, setWasOpen] = useState(open);
  if (open !== wasOpen) {
    setWasOpen(open);
    if (open) {
      setName("");
      setPicked(false);
      setError(null);
    }
  }

  const chosen = picked ? color : firstFree;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    const trimmed = name.trim();
    if (!trimmed) return;
    setBusy(true);
    setError(null);
    try {
      const created = await api.createProfile({ name: trimmed, color: chosen });
      invalidate("profiles");
      invalidate("overview");
      await onCreated(created);
      onClose();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Sheet open={open} onClose={onClose} title="Add a child">
      <form className="newchild" onSubmit={submit}>
        <TextField label="Name" value={name} onChange={setName} autoComplete="off" maxLength={40} placeholder="First name" />
        <fieldset className="swatches">
          <legend className="field-label">Colour</legend>
          <div className="swatch-row">
            {COLOR_KEYS.map((key) => (
              <button key={key} type="button" className="swatch" aria-pressed={chosen === key} aria-label={key} onClick={() => { setColor(key); setPicked(true); }}>
                <Avatar name={name || "A"} color={key} size={40} />
                {chosen === key && (
                  <span className="swatch-check" aria-hidden>
                    <Check size={12} weight="bold" />
                  </span>
                )}
              </button>
            ))}
          </div>
          <p className="field-hint">Only used for the small tile next to the name.</p>
        </fieldset>
        {error && (
          <p className="field-error" role="alert">
            {error}
          </p>
        )}
        <Button type="submit" variant="primary" block loading={busy} disabled={!name.trim()}>
          Add child
        </Button>
      </form>
    </Sheet>
  );
}
