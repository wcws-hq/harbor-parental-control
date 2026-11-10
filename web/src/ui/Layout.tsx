import type { ReactNode } from "react";
import { ArrowClockwise, CaretLeft, CaretRight, Check, Copy, WarningCircle } from "@phosphor-icons/react";
import { back, Link } from "../lib/router";
import { toast } from "../lib/toast";
import { Button, IconButton } from "./Button";

export function PageHeader({ title, subtitle, backTo, actions }: { title: string; subtitle?: string; backTo?: string; actions?: ReactNode }) {
  return (
    <header className="page-head">
      {backTo !== undefined && (
        <IconButton label="Back" className="page-back" onClick={() => back(backTo)}>
          <CaretLeft size={20} />
        </IconButton>
      )}
      <div className="page-head-text">
        <h1 className="page-title truncate">{title}</h1>
        {subtitle && <p className="caption truncate">{subtitle}</p>}
      </div>
      {actions && <div className="page-actions">{actions}</div>}
    </header>
  );
}

export function Group({ title, action, children, note }: { title?: string; action?: ReactNode; children: ReactNode; note?: string }) {
  return (
    <section className="group">
      {(title || action) && (
        <div className="group-head">
          {title && <h2 className="group-title">{title}</h2>}
          {action}
        </div>
      )}
      <div className="group-body">{children}</div>
      {note && <p className="group-note">{note}</p>}
    </section>
  );
}

interface RowProps {
  icon?: ReactNode;
  title: ReactNode;
  detail?: ReactNode;
  trailing?: ReactNode;
  to?: string;
  onClick?: () => void;
  danger?: boolean;
  disabled?: boolean;
  chevron?: boolean;
}

export function Row({ icon, title, detail, trailing, to, onClick, danger, disabled, chevron }: RowProps) {
  const inner = (
    <>
      {icon && <span className="row-icon">{icon}</span>}
      <span className="row-main">
        <span className="row-title">{title}</span>
        {detail && <span className="row-detail">{detail}</span>}
      </span>
      {trailing && <span className="row-trailing">{trailing}</span>}
      {(chevron ?? Boolean(to)) && <CaretRight size={16} className="row-chevron" aria-hidden />}
    </>
  );
  const cls = `row ${danger ? "row-danger" : ""} ${to || onClick ? "row-action" : ""}`;
  if (to) {
    return (
      <Link to={to} className={cls}>
        {inner}
      </Link>
    );
  }
  if (onClick) {
    return (
      <button type="button" className={cls} onClick={onClick} disabled={disabled}>
        {inner}
      </button>
    );
  }
  return <div className={cls}>{inner}</div>;
}

export function Skeleton({ w, h = 14, r = 6, className }: { w?: number | string; h?: number | string; r?: number; className?: string }) {
  return <span className={`skeleton ${className ?? ""}`} style={{ width: w ?? "100%", height: h, borderRadius: r }} aria-hidden />;
}

export function SkeletonRows({ count = 4, avatar }: { count?: number; avatar?: boolean }) {
  return (
    <div className="skeleton-rows" role="status" aria-label="Loading">
      {Array.from({ length: count }, (_, i) => (
        <div key={i} className="skeleton-row">
          {avatar && <Skeleton w={40} h={40} r={10} />}
          <div className="skeleton-lines">
            <Skeleton w={`${55 + ((i * 17) % 35)}%`} />
            <Skeleton w={`${30 + ((i * 23) % 30)}%`} h={11} />
          </div>
        </div>
      ))}
    </div>
  );
}

export function EmptyState({ icon, title, body, action }: { icon: ReactNode; title: string; body: string; action?: ReactNode }) {
  return (
    <div className="empty">
      <span className="empty-icon" aria-hidden>
        {icon}
      </span>
      <h3 className="empty-title">{title}</h3>
      <p className="empty-body">{body}</p>
      {action}
    </div>
  );
}

export function ErrorState({ error, onRetry, compact }: { error: Error; onRetry?: () => void; compact?: boolean }) {
  return (
    <div className={`error-state ${compact ? "error-compact" : ""}`} role="alert">
      <WarningCircle size={compact ? 18 : 24} aria-hidden />
      <div className="error-text">
        <p className="error-title">Could not load this</p>
        <p className="caption">{error.message}</p>
      </div>
      {onRetry && (
        <Button size="sm" icon={<ArrowClockwise size={16} />} onClick={onRetry}>
          Retry
        </Button>
      )}
    </div>
  );
}

export function Banner({ tone = "warn", icon, title, children, action }: { tone?: "warn" | "danger" | "neutral"; icon: ReactNode; title: string; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className={`banner banner-${tone}`} role={tone === "neutral" ? "status" : "alert"}>
      <span className="banner-icon" aria-hidden>
        {icon}
      </span>
      <div className="banner-text">
        <p className="banner-title">{title}</p>
        {children && <div className="banner-body">{children}</div>}
      </div>
      {action}
    </div>
  );
}

export function Progress({ value, max, tone }: { value: number; max: number; tone?: "accent" | "warn" | "danger" }) {
  const ratio = max > 0 ? Math.min(1, Math.max(0, value / max)) : 0;
  return (
    <div className={`progress progress-${tone ?? "accent"}`} role="progressbar" aria-valuemin={0} aria-valuemax={max} aria-valuenow={Math.min(value, max)}>
      <span className="progress-fill" style={{ transform: `scaleX(${ratio})` }} />
    </div>
  );
}

export function Tabs<T extends string>({ value, tabs, onChange, label }: { value: T; tabs: { value: T; label: string }[]; onChange: (v: T) => void; label: string }) {
  return (
    <div className="tabs" role="tablist" aria-label={label}>
      {tabs.map((t) => (
        <button key={t.value} type="button" role="tab" id={`tab-${t.value}`} aria-selected={t.value === value} className="tab" onClick={() => onChange(t.value)}>
          {t.label}
        </button>
      ))}
    </div>
  );
}

export async function copyText(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    const area = document.createElement("textarea");
    area.value = text;
    area.setAttribute("readonly", "");
    area.style.position = "fixed";
    area.style.opacity = "0";
    document.body.appendChild(area);
    area.select();
    const ok = document.execCommand("copy");
    area.remove();
    if (!ok) {
      toast.error("Could not copy. Select the text and copy it by hand.");
      return;
    }
  }
  toast.show("Copied");
}

export function CopyButton({ text, label }: { text: string; label: string }) {
  return (
    <Button size="sm" icon={<Copy size={16} />} onClick={() => void copyText(text)} aria-label={label}>
      Copy
    </Button>
  );
}

export function SavedMark({ state }: { state: "idle" | "saving" | "saved" | "error" }) {
  return (
    <span className={`saved saved-${state}`} role="status" aria-live="polite">
      {state === "saving" && "Saving"}
      {state === "saved" && (
        <>
          <Check size={14} aria-hidden /> Saved
        </>
      )}
      {state === "error" && "Not saved"}
    </span>
  );
}
