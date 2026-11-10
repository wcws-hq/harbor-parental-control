import { useId, useState } from "react";
import { Copy, Plus } from "@phosphor-icons/react";
import type { DayRule } from "../../api/types";
import { weekdayName } from "../../lib/fmt";
import { toast } from "../../lib/toast";
import { Button } from "../../ui/Button";
import { Field, Segmented, Stepper } from "../../ui/Controls";
import { DAY_ORDER, LIMIT_MAX_MIN, LIMIT_STEP_MIN, WEEKDAYS, WEEKEND, dayError, daySummary, fullSchedule, hasWindow, isRestricted, limitLabel } from "./schedule";
import "./rules.css";

const DEFAULT_FROM = "07:00";
const DEFAULT_TO = "20:00";

interface DayProps {
  index: number;
  id: string;
  rule: DayRule;
  onPatch: (patch: Partial<DayRule>) => void;
  onCopy: (targets: readonly number[], label: string) => void;
}

/** Short text under the day chip: what the day is set to at a glance. */
function chipNote(rule: DayRule): string {
  if (rule.off) return "Off";
  if (rule.limitMin > 0) return limitLabel(rule.limitMin);
  if (hasWindow(rule)) return "Hours";
  return "Free";
}

function DayPanel({ index, rule, id: panelId, onPatch, onCopy }: DayProps) {
  const uid = useId();
  const name = weekdayName(index);
  const error = dayError(rule);
  const errorId = `${uid}-err`;
  const windowed = hasWindow(rule);

  return (
    <div className="rules-day-panel" id={panelId} role="group" aria-label={`${name} rules`}>
      <Segmented
        label={`Computer on ${name}`}
        value={rule.off ? "off" : "on"}
        options={[
          { value: "on", label: "Available" },
          { value: "off", label: "Off all day" },
        ]}
        onChange={(v) => onPatch({ off: v === "off" })}
      />
      {rule.off ? (
        <p className="caption">The computer stays locked on {name}.</p>
      ) : (
        <>
          <div className="rules-window">
            <span className="field-label">Allowed hours</span>
            {windowed ? (
              <>
                <div className="rules-times">
                  <Field label="From">
                    {(id) => (
                      <input
                        id={id}
                        type="time"
                        className="input input-time"
                        value={rule.from}
                        aria-invalid={error ? true : undefined}
                        aria-describedby={error ? errorId : undefined}
                        onChange={(e) => onPatch({ from: e.target.value })}
                      />
                    )}
                  </Field>
                  <Field label="To">
                    {(id) => (
                      <input
                        id={id}
                        type="time"
                        className="input input-time"
                        value={rule.to}
                        aria-invalid={error ? true : undefined}
                        aria-describedby={error ? errorId : undefined}
                        onChange={(e) => onPatch({ to: e.target.value })}
                      />
                    )}
                  </Field>
                  <Button variant="ghost" onClick={() => onPatch({ from: "", to: "" })}>
                    No window
                  </Button>
                </div>
                {error && (
                  <p className="field-error" id={errorId} role="alert">
                    {error}
                  </p>
                )}
              </>
            ) : (
              <div className="rules-nowindow">
                <p className="caption">No window. The computer works any time of day.</p>
                <Button size="sm" icon={<Plus size={16} />} onClick={() => onPatch({ from: DEFAULT_FROM, to: DEFAULT_TO })}>
                  Add a window
                </Button>
              </div>
            )}
          </div>
          <div className="rules-limit">
            <span className="field-label">Daily limit</span>
            <Stepper
              label={`daily limit for ${name}`}
              value={rule.limitMin}
              min={0}
              max={LIMIT_MAX_MIN}
              step={LIMIT_STEP_MIN}
              format={limitLabel}
              onChange={(limitMin) => onPatch({ limitMin })}
            />
          </div>
        </>
      )}
      <p className="rules-summary mono">
        {name.slice(0, 3)} {daySummary(rule)}
      </p>
      <div className="rules-copy">
        <Button size="sm" icon={<Copy size={16} />} disabled={error !== null} onClick={() => onCopy(WEEKDAYS, "Monday to Friday")}>
          Copy to weekdays
        </Button>
        <Button size="sm" icon={<Copy size={16} />} disabled={error !== null} onClick={() => onCopy(WEEKEND, "the weekend")}>
          Copy to weekend
        </Button>
      </div>
    </div>
  );
}

export function ScheduleEditor({ schedule, onChange }: { schedule: DayRule[]; onChange: (next: DayRule[]) => void }) {
  const [openDay, setOpenDay] = useState<number | null>(null);
  const uid = useId();
  const days = fullSchedule(schedule);

  const patch = (index: number, change: Partial<DayRule>) => onChange(days.map((d, i) => (i === index ? { ...d, ...change } : d)));

  const copy = (from: number, targets: readonly number[], label: string) => {
    const source = days[from];
    if (!source) return;
    onChange(days.map((d, i) => (targets.includes(i) && i !== from ? { ...source } : d)));
    toast.show(`Copied ${weekdayName(from)} to ${label}`);
  };

  const openRule = openDay === null ? undefined : days[openDay];
  const panelId = `${uid}-panel`;

  return (
    <div className="rules-sched">
      <ul className="rules-daychips" aria-label="Days of the week">
        {DAY_ORDER.map((index) => {
          const rule = days[index];
          if (!rule) return null;
          const error = dayError(rule) !== null;
          const open = openDay === index;
          return (
            <li key={index}>
              <button
                type="button"
                className="rules-daychip"
                data-open={open}
                data-error={error || undefined}
                data-limited={isRestricted(rule) || undefined}
                aria-expanded={open}
                aria-controls={panelId}
                aria-label={`${weekdayName(index)}: ${error ? "check the times" : daySummary(rule)}`}
                onClick={() => setOpenDay(open ? null : index)}
              >
                <span className="rules-daychip-name">{weekdayName(index).slice(0, 3)}</span>
                <span className="rules-daychip-note mono">{error ? "Check" : chipNote(rule)}</span>
              </button>
            </li>
          );
        })}
      </ul>
      {openDay !== null && openRule ? (
        <DayPanel key={openDay} index={openDay} id={panelId} rule={openRule} onPatch={(change) => patch(openDay, change)} onCopy={(targets, label) => copy(openDay, targets, label)} />
      ) : (
        <p className="caption rules-sched-hint">Pick a day to set its allowed hours and daily limit.</p>
      )}
    </div>
  );
}
