import type { FormEvent } from "react";
import { useState } from "react";
import { api } from "../../api/client";
import { Button } from "../../ui/Button";
import { TextField } from "../../ui/Controls";
import { PageHeader } from "../../ui/Layout";
import { invalidate } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import "./more.css";

export function Password() {
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [repeat, setRepeat] = useState("");
  const [busy, setBusy] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);
  const [touched, setTouched] = useState(false);

  const shortNew = next.length > 0 && next.length < 10;
  const mismatch = repeat.length > 0 && repeat !== next;
  const sameAsOld = next.length > 0 && next === current;
  const ready = current.length > 0 && next.length >= 10 && repeat === next && !sameAsOld;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setTouched(true);
    if (!ready) return;
    setBusy(true);
    setFormError(null);
    try {
      await api.changePassword({ current, next });
      toast.show("Password changed");
      invalidate("sessions");
      setCurrent("");
      setNext("");
      setRepeat("");
      setTouched(false);
    } catch (err) {
      setFormError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="more-screen">
      <PageHeader title="Change password" backTo="/more/security" />
      <form className="more-form" onSubmit={submit} noValidate>
        <TextField label="Current password" type="password" value={current} onChange={setCurrent} autoComplete="current-password" required />
        <TextField
          label="New password"
          type="password"
          value={next}
          onChange={setNext}
          autoComplete="new-password"
          hint="At least 10 characters."
          error={shortNew && touched ? "Use at least 10 characters." : sameAsOld ? "Choose a password different from the current one." : null}
          required
        />
        <TextField
          label="Repeat new password"
          type="password"
          value={repeat}
          onChange={setRepeat}
          autoComplete="new-password"
          error={mismatch ? "The passwords do not match." : null}
          required
        />
        <p className="more-note">Changing your password signs out your other devices. This one stays signed in.</p>
        {formError && (
          <p className="field-error" role="alert">
            {formError}
          </p>
        )}
        <div className="more-form-actions">
          <Button type="submit" variant="primary" loading={busy} disabled={!current || !next || !repeat}>
            Change password
          </Button>
        </div>
      </form>
    </div>
  );
}
