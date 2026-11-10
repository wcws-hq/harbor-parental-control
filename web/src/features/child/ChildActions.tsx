import { useState } from "react";
import { ChatCircleText, Eye, Lock, LockOpen, Timer } from "@phosphor-icons/react";
import { api } from "../../api/client";
import type { ChildOverview, Overview } from "../../api/types";
import { invalidate, optimistic } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import { Button } from "../../ui/Button";
import { Stepper } from "../../ui/Controls";
import { duration, minutesLabel } from "../../lib/fmt";
import { ConfirmSheet, Sheet } from "../../ui/Sheet";
import { LiveViewLazy } from "../live/LiveViewLazy";
import "./child.css";

type Open = null | "lock" | "time" | "message" | "live";

export function ChildActions({ child }: { child: ChildOverview }) {
  const [open, setOpen] = useState<Open>(null);
  const { profile } = child;
  const parentLocked = profile.locked;
  const close = () => setOpen(null);
  const canWatch = child.deviceId !== null && child.status !== "offline";

  return (
    <>
      <div className="actions" role="group" aria-label={`Actions for ${profile.name}`}>
        <button type="button" className="action" onClick={() => setOpen("lock")}>
          {parentLocked ? <LockOpen size={20} /> : <Lock size={20} />}
          <span>{parentLocked ? "Unlock" : "Lock"}</span>
        </button>
        <button type="button" className="action" onClick={() => setOpen("time")}>
          <Timer size={20} />
          <span>Add time</span>
        </button>
        <button type="button" className="action" onClick={() => setOpen("message")}>
          <ChatCircleText size={20} />
          <span>Message</span>
        </button>
        <button type="button" className="action" disabled={!canWatch} onClick={() => setOpen("live")} title={canWatch ? undefined : "Needs a computer that is online"}>
          <Eye size={20} />
          <span>Live view</span>
        </button>
      </div>
      <LockSheet child={child} open={open === "lock"} onClose={close} />
      <TimeSheet child={child} open={open === "time"} onClose={close} />
      <MessageSheet child={child} open={open === "message"} onClose={close} />
      {child.deviceId && <LiveViewLazy open={open === "live"} deviceId={child.deviceId} deviceName={child.deviceName ?? "Computer"} childName={profile.name} onClose={close} />}
    </>
  );
}

function LockSheet({ child, open, onClose }: { child: ChildOverview; open: boolean; onClose: () => void }) {
  const { profile } = child;
  const unlocking = profile.locked;
  const confirm = async () => {
    const next = !unlocking;
    try {
      await optimistic<Overview, unknown>(
        "overview",
        (o) => ({
          ...o,
          profiles: o.profiles.map((c) =>
            c.profile.id === profile.id
              ? { ...c, profile: { ...c.profile, locked: next }, status: next ? "locked" : c.status === "locked" ? "idle" : c.status, lockReason: next ? "parent" : c.lockReason === "parent" ? "" : c.lockReason }
              : c,
          ),
        }),
        () => api.lockProfile(profile.id, next),
      );
      toast.show(next ? `${profile.name}'s computer is locked` : `${profile.name}'s computer is unlocked`);
      onClose();
    } catch (err) {
      toast.error(errorText(err));
    } finally {
      invalidate("overview");
      invalidate(`profile:${profile.id}`);
    }
  };
  const stillLocked = unlocking && (child.lockReason === "schedule" || child.lockReason === "limit");
  return (
    <ConfirmSheet
      open={open}
      onClose={onClose}
      title={unlocking ? `Unlock ${profile.name}?` : `Lock ${profile.name}?`}
      confirmLabel={unlocking ? "Unlock" : "Lock now"}
      danger={!unlocking}
      onConfirm={confirm}
      body={
        unlocking ? (
          <p>
            Removes your lock on every computer {profile.name} uses.
            {stillLocked && (child.lockReason === "limit" ? " The daily limit is still reached, so add time as well." : " The schedule still applies right now, so the computer stays locked until the next window.")}
          </p>
        ) : (
          <p>
            {profile.name}'s screen locks right away on every computer, until you unlock it. Anything unsaved stays open behind the lock screen.
          </p>
        )
      }
    />
  );
}

const QUICK = [15, 30, 60];

function TimeSheet({ child, open, onClose }: { child: ChildOverview; open: boolean; onClose: () => void }) {
  const { profile } = child;
  const [custom, setCustom] = useState(45);
  const [busy, setBusy] = useState<number | null>(null);

  const add = async (minutes: number) => {
    setBusy(minutes);
    try {
      await api.bonus(profile.id, minutes);
      toast.show(`Added ${minutesLabel(minutes)} for ${profile.name}`);
      onClose();
    } catch (err) {
      toast.error(errorText(err));
    } finally {
      setBusy(null);
      invalidate("overview");
      invalidate(`profile:${profile.id}`);
    }
  };

  return (
    <Sheet open={open} onClose={onClose} title={`Add time for ${profile.name}`}>
      {child.limitSec !== null ? (
        <p className="caption">
          Today's limit is <span className="mono">{duration(child.limitSec)}</span>, used <span className="mono">{duration(child.usedTodaySec)}</span>. Extra time ends at midnight.
        </p>
      ) : (
        <p className="caption">There is no daily limit today. Extra time only matters when a limit applies.</p>
      )}
      <div className="quick-grid">
        {QUICK.map((m) => (
          <Button key={m} loading={busy === m} disabled={busy !== null} onClick={() => void add(m)}>
            <span className="mono">+{m}</span> min
          </Button>
        ))}
      </div>
      <div className="custom-row">
        <div className="field">
          <span className="field-label">Custom amount</span>
          <Stepper label="minutes" value={custom} onChange={setCustom} min={5} max={480} step={5} format={(v) => `${v} min`} />
        </div>
        <Button variant="primary" loading={busy === custom && !QUICK.includes(custom)} disabled={busy !== null} onClick={() => void add(custom)}>
          Add
        </Button>
      </div>
    </Sheet>
  );
}

const MAX_MESSAGE = 280;

function MessageSheet({ child, open, onClose }: { child: ChildOverview; open: boolean; onClose: () => void }) {
  const { profile } = child;
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);

  const send = async () => {
    setBusy(true);
    try {
      const res = await api.message(profile.id, text.trim());
      if (res.delivered > 0) toast.show(`Sent to ${res.delivered === 1 ? "1 computer" : `${res.delivered} computers`}`);
      else toast.error(`${profile.name} has no computer online to receive it.`);
      if (res.delivered > 0) {
        setText("");
        onClose();
      }
    } catch (err) {
      toast.error(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Sheet
      open={open}
      onClose={onClose}
      title={`Message ${profile.name}`}
      footer={
        <div className="sheet-actions">
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={busy} disabled={!text.trim()} onClick={() => void send()}>
            Send
          </Button>
        </div>
      }
    >
      <div className="field">
        <label className="field-label" htmlFor="msg-text">
          Message
        </label>
        <textarea id="msg-text" className="textarea" value={text} maxLength={MAX_MESSAGE} rows={4} placeholder="Dinner is ready. Please wrap up in 10 minutes." onChange={(e) => setText(e.target.value)} />
        <p className="field-hint">
          Appears on {profile.name}'s screen. <span className="mono">{text.length}/{MAX_MESSAGE}</span>
        </p>
      </div>
    </Sheet>
  );
}
