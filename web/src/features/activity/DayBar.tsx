import { useEffect, useRef, useState } from "react";
import { CaretLeft, CaretRight } from "@phosphor-icons/react";
import { dayKey } from "../../lib/fmt";
import { IconButton } from "../../ui/Button";
import { addDays } from "../reports/range";

const KEY_RE = /^\d{4}-\d{2}-\d{2}$/;

/** A day from the URL, or today when it is missing, malformed or in the future. */
export function parseDay(raw: string | null, today: string): string {
  return raw && KEY_RE.test(raw) && raw <= today ? raw : today;
}

/** The current time, refreshed every 30 seconds. */
export function useClock(): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = window.setInterval(() => setNow(Date.now()), 30_000);
    return () => window.clearInterval(t);
  }, []);
  return now;
}

/** Today's calendar day in the settings time zone; moves on at midnight even if the page stays open. */
export function useToday(): string {
  return dayKey(useClock());
}

interface Props {
  day: string;
  today: string;
  onChange: (day: string) => void;
}

/** Today / Yesterday shortcuts, a date picker and previous / next day arrows. */
export function DayBar({ day, today, onChange }: Props) {
  const input = useRef<HTMLInputElement>(null);
  const yesterday = addDays(today, -1);
  const openPicker = () => {
    try {
      input.current?.showPicker();
    } catch {
      // Some browsers only open the picker from their own calendar button; the field still works by typing.
    }
  };
  return (
    <div className="daybar" role="group" aria-label="Day">
      <div className="daybar-chips">
        <button type="button" className="filter" aria-pressed={day === today} onClick={() => onChange(today)}>
          Today
        </button>
        <button type="button" className="filter" aria-pressed={day === yesterday} onClick={() => onChange(yesterday)}>
          Yesterday
        </button>
      </div>
      <div className="daybar-nav">
        <IconButton label="Previous day" onClick={() => onChange(addDays(day, -1))}>
          <CaretLeft size={20} />
        </IconButton>
        <label className="daybar-date">
          <span className="sr-only">Pick a day</span>
          <input
            ref={input}
            type="date"
            className="mono"
            value={day}
            max={today}
            required
            onClick={openPicker}
            onChange={(e) => {
              const next = e.target.value;
              if (KEY_RE.test(next) && next <= today) onChange(next);
            }}
          />
        </label>
        <IconButton label="Next day" disabled={day >= today} onClick={() => onChange(addDays(day, 1))}>
          <CaretRight size={20} />
        </IconButton>
      </div>
    </div>
  );
}
