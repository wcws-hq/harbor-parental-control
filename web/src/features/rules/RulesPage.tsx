import { useState } from "react";
import { CaretRight, Plus, UserPlus } from "@phosphor-icons/react";
import type { Profile } from "../../api/types";
import { useProfiles } from "../../lib/data";
import { plural } from "../../lib/fmt";
import { Link, navigate } from "../../lib/router";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { EmptyState, ErrorState, Group, PageHeader, SkeletonRows } from "../../ui/Layout";
import { NewChildSheet } from "../child/NewChildSheet";
import { dayAt, isRestricted } from "./schedule";
import "./rules.css";

function scheduleSummary(profile: Profile): string {
  const limited = [0, 1, 2, 3, 4, 5, 6].filter((i) => isRestricted(dayAt(profile.schedule, i)));
  if (limited.length === 0) return "no time limits";
  if (limited.length === 7) return "time limits every day";
  const schoolNights = limited.length === 5 && [0, 1, 2, 3, 4].every((i) => limited.includes(i));
  return schoolNights ? "school nights limited" : `limits on ${plural(limited.length, "day")}`;
}

function summary(profile: Profile): string {
  const parts = [profile.mode === "open" ? "Open web" : "Approved sites only"];
  if (profile.blocked.length > 0) parts.push(plural(profile.blocked.length, "blocked site"));
  parts.push(scheduleSummary(profile));
  return parts.join(", ");
}

export function RulesPage() {
  const profiles = useProfiles();
  const [adding, setAdding] = useState(false);
  const list = profiles.data ?? [];

  const add = (
    <Button size="sm" variant="primary" icon={<Plus size={16} />} onClick={() => setAdding(true)}>
      Add child
    </Button>
  );

  return (
    <>
      <PageHeader title="Rules" subtitle="Web, schedule and alerts for each child" actions={list.length > 0 ? add : undefined} />
      <div className="rules-list">
        {profiles.loading && <SkeletonRows count={3} avatar />}
        {profiles.error && <ErrorState error={profiles.error} onRetry={() => void profiles.reload()} />}
        {profiles.data && list.length === 0 && (
          <EmptyState
            icon={<UserPlus size={24} />}
            title="Add the first child"
            body="Each child gets their own rules for websites, screen time and alerts. Add a child, then link their computer account to them."
            action={
              <Button variant="primary" icon={<Plus size={18} />} onClick={() => setAdding(true)}>
                Add child
              </Button>
            }
          />
        )}
        {list.length > 0 && (
          <Group>
            {list.map((p, i) => (
              <Link key={p.id} to={`/children/${encodeURIComponent(p.id)}?tab=rules`} className="row row-action enter" style={{ "--i": i } as React.CSSProperties}>
                <Avatar name={p.name} color={p.color} />
                <span className="row-main">
                  <span className="row-title">{p.name}</span>
                  <span className="row-detail">{summary(p)}</span>
                </span>
                <CaretRight size={16} className="row-chevron" aria-hidden />
              </Link>
            ))}
          </Group>
        )}
      </div>
      <NewChildSheet open={adding} onClose={() => setAdding(false)} onCreated={(p) => navigate(`/children/${encodeURIComponent(p.id)}?tab=rules`)} />
    </>
  );
}
