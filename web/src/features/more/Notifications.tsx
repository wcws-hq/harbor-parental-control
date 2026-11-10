import { useCallback, useEffect, useState } from "react";
import { BellRinging, BellSlash, DeviceMobile, HandPalm, HourglassMedium, ShieldWarning, Timer, Warning } from "@phosphor-icons/react";
import { api } from "../../api/client";
import { Button } from "../../ui/Button";
import { Switch } from "../../ui/Controls";
import { Banner, ErrorState, Group, PageHeader, Row, Skeleton } from "../../ui/Layout";
import { useSettings } from "../../lib/data";
import type { PushState } from "../../lib/push";
import { disablePush, enablePush, platformKind, readPushState } from "../../lib/push";
import { invalidate } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import { Setting } from "./Setting";
import "./more.css";

function InstallSteps() {
  return (
    <Banner tone="neutral" icon={<DeviceMobile size={20} />} title="Add Harbor to your Home Screen first">
      <p>iPhone only allows notifications for apps on the Home Screen.</p>
      <ol className="more-steps more-steps-tight">
        <li>Open this page in Safari.</li>
        <li>Tap the Share button, then Add to Home Screen.</li>
        <li>Open Harbor from the Home Screen and come back to this screen.</li>
      </ol>
    </Banner>
  );
}

function DeniedHelp() {
  const platform = platformKind();
  return (
    <Banner tone="warn" icon={<BellSlash size={20} />} title="Notifications are blocked">
      {platform === "ios" ? (
        <p>Open the Settings app, tap Notifications, choose Harbor, and turn on Allow Notifications. Then return here.</p>
      ) : platform === "android" ? (
        <p>Open your browser menu, then Settings, Site settings, Notifications. Find this site and set it to Allow. Then return here.</p>
      ) : (
        <p>Click the icon at the left of the address bar, open Site settings, and set Notifications to Allow. Then reload this page.</p>
      )}
    </Banner>
  );
}

export function Notifications() {
  const settings = useSettings();
  const [state, setState] = useState<PushState | null>(null);
  const [busy, setBusy] = useState(false);
  const [testing, setTesting] = useState(false);

  const refresh = useCallback(async () => {
    setState(await readPushState());
  }, []);

  useEffect(() => {
    void readPushState().then(setState);
    const onVisible = () => {
      if (document.visibilityState === "visible") void refresh();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => document.removeEventListener("visibilitychange", onVisible);
  }, [refresh]);

  const toggle = async (on: boolean) => {
    setBusy(true);
    try {
      if (on) await enablePush();
      else await disablePush();
      invalidate("settings");
      toast.show(on ? "Notifications turned on" : "Notifications turned off");
    } catch (err) {
      toast.error(errorText(err));
    } finally {
      await refresh();
      setBusy(false);
    }
  };

  const test = async () => {
    setTesting(true);
    try {
      const { sent } = await api.pushTest();
      if (sent > 0) toast.show(`${sent} sent`);
      else toast.error("0 sent. This device may not be registered with the server. Turn notifications off and on again, then retry.");
    } catch (err) {
      toast.error(errorText(err));
    } finally {
      setTesting(false);
    }
  };

  const server = settings.data?.push;

  return (
    <div className="more-screen">
      <PageHeader title="Notifications" backTo="/more" />
      <div className="section-stack">
        {state === null && (
          <div className="more-skeleton" role="status" aria-label="Checking this device">
            <Skeleton h={56} />
            <Skeleton h={44} w="50%" />
          </div>
        )}
        {state === "unsupported" && (
          <Banner tone="neutral" icon={<BellSlash size={20} />} title="This browser cannot receive notifications">
            Use Safari on an iPhone (iOS 16.4 or later, added to the Home Screen), Chrome on Android, or a current desktop browser.
          </Banner>
        )}
        {state === "needs-install" && <InstallSteps />}
        {state === "denied" && <DeniedHelp />}
        {(state === "unsubscribed" || state === "subscribed") && (
          <Group>
            <Setting
              title="Notifications on this device"
              description={state === "subscribed" ? "This device is subscribed." : "Off. Requests wait in the app until you open it."}
              control={<Switch checked={state === "subscribed"} label="Notifications on this device" disabled={busy || (state === "unsubscribed" && server?.configured === false)} onChange={(on) => void toggle(on)} />}
            >
              {state === "subscribed" && (
                <Button icon={<BellRinging size={18} />} loading={testing} onClick={() => void test()}>
                  Send a test notification
                </Button>
              )}
            </Setting>
          </Group>
        )}

        <Group title="What you get notified about" note="Site and time requests can be answered from the notification itself, without opening the app.">
          <Row icon={<HandPalm size={20} />} title="Site requests" detail="A child asks to open a blocked site. Allow for an hour or deny right from the notification." />
          <Row icon={<Timer size={20} />} title="Time requests" detail="A child asks for more computer time. Allow 30 minutes or deny from the notification." />
          <Row icon={<HourglassMedium size={20} />} title="Limit reached" detail="A child hits the daily limit or the schedule ends and the computer locks." />
          <Row icon={<Warning size={20} />} title="Alert words" detail="A word on your alert list is searched for or typed." />
          <Row icon={<ShieldWarning size={20} />} title="Tampering" detail="Someone changes the proxy, removes the certificate or tries to stop the agent." />
        </Group>

        <Group title="Server">
          {settings.error && !server && <ErrorState compact error={settings.error} onRetry={() => void settings.reload()} />}
          {settings.loading && <Skeleton h={44} />}
          {server && (
            <>
              <div className="more-kv">
                <span className="more-kv-label">Push delivery</span>
                <span className="more-kv-value">{server.configured ? "Ready" : "Not set up"}</span>
              </div>
              <div className="more-kv">
                <span className="more-kv-label">Subscribed devices</span>
                <span className="more-kv-value mono">{server.subscriptions}</span>
              </div>
            </>
          )}
        </Group>
        {server && !server.configured && (
          <p className="caption">This server has no push keys yet, so notifications cannot be turned on.</p>
        )}
      </div>
    </div>
  );
}
