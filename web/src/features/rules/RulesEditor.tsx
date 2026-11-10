import { useEffect, useId, useState } from "react";
import type { ReactNode } from "react";
import { CalendarBlank, Check, CheckCircle, Globe, ListChecks, MagnifyingGlass, SquaresFour, TextAa, Trash } from "@phosphor-icons/react";
import { api } from "../../api/client";
import type { Overview, Profile } from "../../api/types";
import { normaliseDomain } from "../../lib/fmt";
import { useProfile } from "../../lib/data";
import { invalidate, setCache } from "../../lib/store";
import { navigate } from "../../lib/router";
import { errorText, toast } from "../../lib/toast";
import { ChipList, Segmented, Switch } from "../../ui/Controls";
import { ErrorState, Group, Row, Skeleton, Tabs } from "../../ui/Layout";
import { ConfirmSheet } from "../../ui/Sheet";
import { CategoryGrid, CategorySkeleton } from "./CategoryGrid";
import { PackGrid, PackSkeleton } from "./PackGrid";
import { GrantsList } from "./GrantsList";
import { ScheduleEditor } from "./ScheduleEditor";
import { useProfileDraft } from "./useProfileDraft";
import "./rules.css";

type Confirm = "safe" | "remove" | null;

const MODES = [
  { value: "open", label: "Open web" },
  { value: "approved", label: "Approved sites only" },
] as const;

function keyword(raw: string): string | null {
  const word = raw.trim().toLowerCase();
  return word || null;
}

type SiteList = "blocked" | "allowed" | "ask";

const SITE_HINTS: Record<SiteList, string> = {
  blocked: "These never open and the block page has no Ask button.",
  allowed: "These open every time, including in approved sites only mode.",
  ask: "These show the block page with an Ask permission button. You decide each time.",
};

function Hint({ children }: { children: string }) {
  return <p className="caption rules-hint">{children}</p>;
}

interface PanelProps {
  id: string;
  icon: ReactNode;
  title: string;
  desc: string;
  children: ReactNode;
}

function Panel({ id, icon, title, desc, children }: PanelProps) {
  const titleId = useId();
  return (
    <section className="rpanel" id={`rules-${id}`} aria-labelledby={titleId}>
      <header className="rpanel-head">
        <span className="rpanel-icon" aria-hidden>
          {icon}
        </span>
        <div className="rpanel-text">
          <h2 className="rpanel-title" id={titleId}>
            {title}
          </h2>
          <p className="rpanel-desc">{desc}</p>
        </div>
      </header>
      <div className="rpanel-body">{children}</div>
    </section>
  );
}

function PanelSkeleton({ rows = 2, children }: { rows?: number; children?: ReactNode }) {
  return (
    <div className="rpanel">
      <div className="rpanel-head">
        <Skeleton w={36} h={36} r={10} />
        <div className="rpanel-text">
          <Skeleton w="40%" h={16} />
          <Skeleton w="70%" h={12} />
        </div>
      </div>
      <div className="rpanel-body">
        {children ??
          Array.from({ length: rows }, (_, i) => <Skeleton key={i} h={i === 0 ? 36 : 14} r={10} />)}
      </div>
    </div>
  );
}

const SECTIONS = [
  { id: "access", label: "Web access" },
  { id: "approvals", label: "Approvals" },
  { id: "categories", label: "Categories" },
  { id: "sites", label: "Sites" },
  { id: "packs", label: "Word packs" },
  { id: "search", label: "Search" },
  { id: "schedule", label: "Schedule" },
] as const;

type SectionId = (typeof SECTIONS)[number]["id"];
type SaveState = "idle" | "saving" | "saved" | "error";

function SaveStatus({ state }: { state: SaveState }) {
  return (
    <div className="rules-status">
      <span className="rules-status-note caption">Changes save automatically</span>
      <span className={`rules-status-mark rules-status-${state}`} role="status" aria-live="polite">
        {state === "saved" || state === "idle" ? <Check size={14} weight="bold" aria-hidden /> : <span className="rules-status-dot" aria-hidden />}
        {state === "saving" ? "Saving" : state === "error" ? "Not saved" : "Saved"}
      </span>
    </div>
  );
}

function SectionIndex() {
  const [active, setActive] = useState<SectionId>("access");

  useEffect(() => {
    const visible = new Set<SectionId>();
    const observer = new IntersectionObserver(
      (entries) => {
        for (const e of entries) {
          const id = e.target.id.replace("rules-", "") as SectionId;
          if (e.isIntersecting) visible.add(id);
          else visible.delete(id);
        }
        const first = SECTIONS.find((s) => visible.has(s.id));
        if (first) setActive(first.id);
      },
      { rootMargin: "-150px 0px -55% 0px" },
    );
    for (const s of SECTIONS) {
      const el = document.getElementById(`rules-${s.id}`);
      if (el) observer.observe(el);
    }
    return () => observer.disconnect();
  }, []);

  const go = (id: SectionId) => {
    setActive(id);
    const smooth = !window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    document.getElementById(`rules-${id}`)?.scrollIntoView({ behavior: smooth ? "smooth" : "auto", block: "start" });
  };

  return (
    <nav className="rules-index" aria-label="Rules sections">
      {SECTIONS.map((s) => (
        <button key={s.id} type="button" className="rules-index-link" aria-current={active === s.id ? "true" : undefined} onClick={() => go(s.id)}>
          {s.label}
        </button>
      ))}
    </nav>
  );
}

function EditorSkeleton() {
  return (
    <div className="rules-editor" role="status" aria-label="Loading rules">
      <div className="rules-bar">
        <div className="rules-index">
          {SECTIONS.map((s) => (
            <Skeleton key={s.id} w={72} h={32} r={8} />
          ))}
        </div>
      </div>
      <div className="rules-stack">
        <div className="rules-pair">
          <PanelSkeleton rows={3} />
          <PanelSkeleton rows={3} />
        </div>
        <PanelSkeleton>
          <CategorySkeleton />
        </PanelSkeleton>
        <PanelSkeleton rows={3} />
        <PanelSkeleton>
          <PackSkeleton />
        </PanelSkeleton>
      </div>
    </div>
  );
}

function EditorBody({ server }: { server: Profile }) {
  const { profile, state, update, discard } = useProfileDraft(server);
  const [confirm, setConfirm] = useState<Confirm>(null);
  const [sites, setSites] = useState<SiteList>("blocked");
  const set = <K extends keyof Profile>(key: K, value: Profile[K]) => update((p) => ({ ...p, [key]: value }));

  const remove = async () => {
    try {
      await api.deleteProfile(profile.id);
    } catch (err) {
      toast.error(errorText(err));
      return;
    }
    discard();
    setCache<Profile[]>("profiles", (list) => list?.filter((p) => p.id !== profile.id));
    setCache<Overview>("overview", (o) => o && { ...o, profiles: o.profiles.filter((c) => c.profile.id !== profile.id) });
    setConfirm(null);
    navigate("/rules");
    invalidate("overview");
    invalidate("profiles");
    invalidate("devices");
    invalidate("settings");
  };

  const siteTabs = [
    { value: "blocked" as const, label: `Blocked${profile.blocked.length ? ` ${profile.blocked.length}` : ""}` },
    { value: "allowed" as const, label: `Always allowed${profile.allowed.length ? ` ${profile.allowed.length}` : ""}` },
    { value: "ask" as const, label: `Ask first${profile.ask.length ? ` ${profile.ask.length}` : ""}` },
  ];

  return (
    <div className="rules-editor">
      <div className="rules-bar">
        <SectionIndex />
        <SaveStatus state={state} />
      </div>

      <div className="rules-stack">
        <div className="rules-pair">
          <Panel id="access" icon={<Globe size={20} />} title="Web access" desc="Choose how open the web is for this child.">
            <Segmented label="Web access" value={profile.mode} options={[...MODES]} onChange={(mode) => set("mode", mode)} />
            <p className="caption rules-mode">
              {profile.mode === "open"
                ? "Everything works except what you block."
                : `Only sites on your allowed list and sites you approve open. Everything else shows the block page, where ${profile.name} can ask.`}
            </p>
          </Panel>

          <Panel id="approvals" icon={<CheckCircle size={20} />} title="Active approvals" desc="Sites you have allowed for a while.">
            <GrantsList profile={server} />
          </Panel>
        </div>

        <Panel id="categories" icon={<SquaresFour size={20} />} title="Blocked categories" desc="Allow, ask first, or block whole groups of sites.">
          <CategoryGrid profile={profile} onChange={update} />
        </Panel>

        <Panel id="sites" icon={<ListChecks size={20} />} title="Sites" desc="Your own lists, checked before the categories.">
          <Tabs label="Site lists" value={sites} tabs={siteTabs} onChange={setSites} />
          <div className="rules-sitepane" role="tabpanel" aria-labelledby={`tab-${sites}`}>
            <Hint>{SITE_HINTS[sites]}</Hint>
            {sites === "blocked" && <ChipList key="blocked" label="Blocked sites" items={profile.blocked} onChange={(v) => set("blocked", v)} placeholder="example.com" normalise={normaliseDomain} invalidText="is not a valid website" emptyText="No sites blocked." />}
            {sites === "allowed" && <ChipList key="allowed" label="Always allowed sites" items={profile.allowed} onChange={(v) => set("allowed", v)} placeholder="school.example.org" normalise={normaliseDomain} invalidText="is not a valid website" emptyText="No sites on this list." />}
            {sites === "ask" && <ChipList key="ask" label="Ask-first sites" items={profile.ask} onChange={(v) => set("ask", v)} placeholder="example.com" normalise={normaliseDomain} invalidText="is not a valid website" emptyText="No sites on this list." />}
          </div>
        </Panel>

        <Panel id="packs" icon={<TextAa size={20} />} title="Word packs" desc="Ready-made word lists. Alert tells you when a search uses one. Block stops the search and tells you too.">
          <PackGrid profile={profile} onChange={update} />
        </Panel>

        <Panel id="search" icon={<MagnifyingGlass size={20} />} title="Search" desc="Safe search and your own words.">
          <div className="rules-switchrow">
            <div className="rules-switchtext">
              <span className="rules-sub">Safe search</span>
              <span className="caption">Forces safe search on Google, Bing, DuckDuckGo and YouTube.</span>
            </div>
            <Switch label="Safe search" checked={profile.safeSearch} onChange={(on) => (on ? set("safeSearch", true) : setConfirm("safe"))} />
          </div>
          <div className="rules-subblock">
            <span className="rules-sub">Your own words</span>
            <Hint>{`Words you add for ${profile.name} only. These work alongside the packs.`}</Hint>
            <span className="rules-sub rules-sub-small">Block words</span>
            <Hint>A page or search is blocked if it contains one of these words.</Hint>
            <ChipList label="Block keywords" items={profile.blockKeywords} onChange={(v) => set("blockKeywords", v)} placeholder="Add a word" normalise={keyword} mono={false} emptyText="No words blocked." />
            <span className="rules-sub rules-sub-small">Alert words</span>
            <Hint>These stay allowed, but you get an alert when one shows up.</Hint>
            <ChipList label="Alert keywords" items={profile.alertKeywords} onChange={(v) => set("alertKeywords", v)} placeholder="Add a word" normalise={keyword} mono={false} emptyText="No alert words." />
          </div>
        </Panel>

        <Panel id="schedule" icon={<CalendarBlank size={20} />} title="Schedule" desc="Allowed hours and a daily limit for each day.">
          <ScheduleEditor schedule={profile.schedule} onChange={(next) => set("schedule", next)} />
        </Panel>
      </div>

      <div className="rules-remove">
        <Group>
          <Row danger icon={<Trash size={20} />} title={`Remove ${profile.name}`} detail="Deletes this child and their rules." onClick={() => setConfirm("remove")} />
        </Group>
      </div>

      <ConfirmSheet
        open={confirm === "safe"}
        onClose={() => setConfirm(null)}
        title="Turn off safe search?"
        confirmLabel="Turn off"
        danger
        body={`Google, Bing, DuckDuckGo and YouTube will show unfiltered results to ${profile.name}.`}
        onConfirm={() => {
          set("safeSearch", false);
          setConfirm(null);
        }}
      />
      <ConfirmSheet
        open={confirm === "remove"}
        onClose={() => setConfirm(null)}
        title={`Remove ${profile.name}?`}
        confirmLabel="Remove child"
        danger
        body={`${profile.name}'s rules are deleted. Their computer accounts go to your default child when Harbor mapped them itself; accounts you assigned wait until you choose again.`}
        onConfirm={remove}
      />
    </div>
  );
}

export function RulesEditor({ profileId }: { profileId: string }) {
  const query = useProfile(profileId);
  if (query.loading) return <EditorSkeleton />;
  if (query.error) return <ErrorState error={query.error} onRetry={() => void query.reload()} />;
  if (!query.data) return null;
  return <EditorBody key={profileId} server={query.data} />;
}
