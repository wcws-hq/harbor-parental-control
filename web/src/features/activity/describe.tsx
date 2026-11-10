import type { ReactNode } from "react";
import {
  AppWindow,
  Globe,
  HandPalm,
  Lock,
  LockOpen,
  MagnifyingGlass,
  Prohibit,
  ShieldWarning,
  SignIn,
  SignOut,
  Timer,
  Warning,
} from "@phosphor-icons/react";
import type { BlockData, SessionData, StoredEvent } from "../../api/types";
import { duration, durationLabel } from "../../lib/fmt";

interface Described {
  icon: ReactNode;
  title: ReactNode;
  meta?: ReactNode;
  tone?: "warn" | "danger";
}

export function blockReason(d: BlockData): string {
  switch (d.reason) {
    case "blacklist":
      return "On your blocked list";
    case "category":
      return `Category: ${d.detail}`;
    case "ask-list":
      return d.askable ? "Needs permission" : "Ask-first site";
    case "not-approved":
      return "Not on the approved list";
    case "keyword":
      return `Blocked search: ${d.detail}`;
    default:
      return d.reason;
  }
}

export function sessionText(d: SessionData, user: string): string {
  const who = user || "Account";
  switch (d.state) {
    case "login":
      return `${who} signed in`;
    case "logout":
      return `${who} signed out`;
    case "lock":
      return `${who} locked the screen`;
    case "unlock":
      return `${who} unlocked the screen`;
    case "forced-lock":
      return d.why === "schedule" ? "Locked by schedule" : d.why === "limit" ? "Locked, daily limit reached" : d.why === "parent" ? "Locked by you" : "Locked";
    default:
      return who;
  }
}

function sessionIcon(d: SessionData): ReactNode {
  switch (d.state) {
    case "login":
      return <SignIn size={20} />;
    case "logout":
      return <SignOut size={20} />;
    case "unlock":
      return <LockOpen size={20} />;
    default:
      return <Lock size={20} />;
  }
}

export function describe(ev: StoredEvent, flagged: boolean): Described {
  switch (ev.kind) {
    case "web":
      return { icon: <Globe size={20} />, title: <span className="truncate">{ev.data.title || ev.data.host}</span>, meta: <span className="mono truncate">{ev.data.host}</span> };
    case "search":
      return {
        icon: <MagnifyingGlass size={20} />,
        title: <span className="truncate">&ldquo;{ev.data.query}&rdquo;</span>,
        meta: <span className="truncate">{ev.data.engine}{flagged ? ", matched an alert word" : ""}</span>,
        tone: flagged ? "warn" : undefined,
      };
    case "block":
      return {
        icon: <Prohibit size={20} />,
        title: <span className="mono truncate">{ev.data.host}</span>,
        meta:
          ev.data.source === "dns" ? (
            <>
              <span className="ev-tag">DNS</span>
              <span className="truncate">Blocked at name lookup</span>
            </>
          ) : (
            <span className="truncate">{blockReason(ev.data)}</span>
          ),
      };
    case "app":
      return {
        icon: <AppWindow size={20} />,
        title: <span className="truncate">{ev.data.app}</span>,
        meta: <span className="truncate">{ev.data.title ? `${ev.data.title}, ` : ""}<span className="mono">{duration(ev.data.seconds)}</span></span>,
      };
    case "session":
      return { icon: sessionIcon(ev.data), title: <span className="truncate">{sessionText(ev.data, ev.user)}</span> };
    case "request": {
      const d = ev.data;
      if (!d.host) {
        const text = d.status === "pending" ? "Asked for more time" : d.status === "allowed" ? "More time approved" : "More time denied";
        return { icon: <Timer size={20} />, title: <span className="truncate">{text}</span>, meta: d.decidedBy ? <span className="truncate">by {d.decidedBy}</span> : undefined };
      }
      const outcome = d.status === "pending" ? "Asked for" : d.status === "allowed" ? `Allowed for ${durationLabel(d.duration)}:` : "Denied";
      return { icon: <HandPalm size={20} />, title: <span className="truncate">{outcome} <span className="mono">{d.host}</span></span>, meta: d.decidedBy ? <span className="truncate">by {d.decidedBy}</span> : undefined };
    }
    case "alert":
      return {
        icon: <Warning size={20} />,
        title: <span className="truncate">Alert word &ldquo;{ev.data.term}&rdquo;</span>,
        meta: <span className="truncate">{ev.data.pack ? `${ev.data.pack}. ` : ""}In a search: {ev.data.detail}</span>,
        tone: "warn",
      };
    case "tamper":
      return { icon: <ShieldWarning size={20} />, title: <span className="truncate">Tampering detected</span>, meta: <span className="truncate">{ev.data.detail}</span>, tone: "danger" };
  }
}
