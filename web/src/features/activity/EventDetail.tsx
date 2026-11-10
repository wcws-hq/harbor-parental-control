import type { ReactNode } from "react";
import type { StoredEvent } from "../../api/types";
import { dateTime, durationLabel, duration } from "../../lib/fmt";
import { Link } from "../../lib/router";
import { CopyButton } from "../../ui/Layout";
import { blockReason, sessionText } from "./describe";

function Item({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="detail-item">
      <dt className="caption">{label}</dt>
      <dd>{children}</dd>
    </div>
  );
}

export function EventDetail({ event, childName }: { event: StoredEvent; childName: string }) {
  return (
    <dl className="detail">
      <Item label="When">
        <span className="mono">{dateTime(event.ts)}</span>
      </Item>
      <Item label="Who">{childName}</Item>
      {event.user && (
        <Item label="Account">
          <span className="mono">{event.user}</span>
        </Item>
      )}
      <Item label="Computer">{event.deviceName}</Item>
      <Body event={event} />
    </dl>
  );
}

function Body({ event }: { event: StoredEvent }) {
  switch (event.kind) {
    case "web":
      return (
        <>
          {event.data.title && <Item label="Page">{event.data.title}</Item>}
          <Item label="Address">
            <span className="mono detail-wrap">{event.data.url || event.data.host}</span>
            <CopyButton text={event.data.url || event.data.host} label="Copy address" />
          </Item>
          {event.data.browser && <Item label="Browser">{event.data.browser}</Item>}
          {!event.data.decrypted && <p className="caption">Only the website name is visible for this visit, because the page was not opened by the filter.</p>}
        </>
      );
    case "search":
      return (
        <>
          <Item label="Search">&ldquo;{event.data.query}&rdquo;</Item>
          <Item label="Engine">{event.data.engine}</Item>
        </>
      );
    case "block":
      return (
        <>
          <Item label="Website">
            <span className="mono detail-wrap">{event.data.host}</span>
          </Item>
          <Item label="Why">{blockReason(event.data)}</Item>
          {event.data.source === "dns" ? (
            <Item label="Where">Blocked before the app connected</Item>
          ) : (
            <Item label="Could ask">{event.data.askable ? "Yes, the block page offered Ask permission" : "No"}</Item>
          )}
        </>
      );
    case "app":
      return (
        <>
          <Item label="App">{event.data.app}</Item>
          {event.data.title && <Item label="Window">{event.data.title}</Item>}
          <Item label="Time in app">
            <span className="mono">{duration(event.data.seconds)}</span>
          </Item>
        </>
      );
    case "session":
      return <Item label="Event">{sessionText(event.data, event.user)}</Item>;
    case "request":
      return (
        <>
          <Item label="Asked for">{event.data.host ? <span className="mono">{event.data.host}</span> : "More computer time"}</Item>
          <Item label="Outcome">
            {event.data.status === "pending" ? "Waiting for an answer" : event.data.status === "allowed" ? (event.data.host ? `Allowed for ${durationLabel(event.data.duration)}` : "Approved") : "Denied"}
            {event.data.decidedBy ? ` by ${event.data.decidedBy}` : ""}
          </Item>
          <Link to={`/requests/${event.data.requestId}`} className="detail-link">
            Open request
          </Link>
        </>
      );
    case "alert":
      return (
        <>
          <Item label="Word">&ldquo;{event.data.term}&rdquo;</Item>
          {event.data.pack && <Item label="Word list">{event.data.pack}</Item>}
          <Item label="Where">In a search</Item>
          <Item label="Context">{event.data.detail}</Item>
        </>
      );
    case "tamper":
      return <Item label="What happened">{event.data.detail}</Item>;
  }
}
