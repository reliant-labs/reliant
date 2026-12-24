// Copyright (c) 2026 Reliant Labs

/**
 * Push notifications in settings, the same on a computer and a phone: turn them
 * on for this browser, see every device that gets them, send one a test, and
 * remove it. Which events notify is not decided here.
 */

import { useState, useSyncExternalStore, type MouseEvent } from "react";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import Button from "../forge-ui/button";
import { InstallSheet } from "../Mobile/MobileInstallMenuItem";
import { PushOutcome, type PushDevice } from "../../gen/reliant/v1/push_pb";
import {
  useListPushDevices,
  useRegisterPushDevice,
  useRemovePushDevice,
  useSendTestPush,
} from "../../hooks/push-service-hooks_gen";
import {
  pushSupport,
  readPushRecord,
  registrationRequest,
  releaseThisDevice,
  subscribePushRecord,
  subscribeThisBrowser,
  writePushRecord,
  type PushSupport,
} from "../../lib/pushDevice";
import { formatRelativeTime } from "../../lib/relativeTime";
import { toast } from "../../lib/toast-manager";
import { cn } from "../../lib/utils";
import { useAuthStore } from "../../store/authStore";

export function PushDevices({ className, touch = false }: { className?: string; touch?: boolean }) {
  const userId = useAuthStore((s) => s.user?.id);
  const { data, error, refetch } = useListPushDevices({}, { enabled: userId !== undefined });
  const record = useSyncExternalStore(subscribePushRecord, readPushRecord);
  const support = pushSupport();
  const permission = support === "yes" ? Notification.permission : "default";

  const devices = data?.devices ?? [];
  // The server's list decides: a device removed elsewhere is off here too.
  const thisId =
    permission === "granted" && record?.userId === userId ? devices.find((d) => d.id === record?.deviceId)?.id : undefined;

  return (
    <section className={cn("space-y-3", className)} aria-labelledby="push-devices-title" data-testid="push-devices">
      <div>
        <h3 id="push-devices-title" className="text-ui font-medium text-foreground">
          Push notifications
        </h3>
        <p className="mt-0.5 text-meta text-muted-foreground">
          Reach you on a phone or in a browser with no Reliant page open. They show a short title, never what an agent wrote.
        </p>
      </div>

      {data?.available ? (
        <>
          {thisId === undefined && (
            <ThisBrowser
              support={support}
              blocked={permission === "denied"}
              vapidPublicKey={data.vapidPublicKey}
              userId={userId}
              touch={touch}
            />
          )}
          {devices.length > 0 && (
            <ul className="divide-y divide-border-subtle" aria-label="Devices with push notifications">
              {devices.map((device) => (
                <DeviceRow key={device.id} device={device} isThis={device.id === thisId} touch={touch} />
              ))}
            </ul>
          )}
        </>
      ) : data ? (
        <p className="text-ui text-muted-foreground">Push notifications are not set up on this server.</p>
      ) : error ? (
        <div className="flex items-center justify-between gap-3">
          <p className="text-ui text-muted-foreground">Could not load your devices.</p>
          <PushButton touch={touch} onClick={() => void refetch()}>
            Try again
          </PushButton>
        </div>
      ) : (
        <p className="text-ui text-muted-foreground">Loading…</p>
      )}
    </section>
  );
}

/** What this browser can do about not being a device yet. */
function ThisBrowser({
  support,
  blocked,
  vapidPublicKey,
  userId,
  touch,
}: {
  support: PushSupport;
  blocked: boolean;
  vapidPublicKey: string;
  userId: string | undefined;
  touch: boolean;
}) {
  const register = useRegisterPushDevice();
  const [busy, setBusy] = useState(false);
  const [refused, setRefused] = useState(false);
  const [sheetOpener, setSheetOpener] = useState<HTMLElement | null>(null);

  if (support === "desktop") {
    return <p className="text-ui text-muted-foreground">The desktop app shows its own notifications, so it is not a device here.</p>;
  }
  if (support === "no") {
    return <p className="text-ui text-muted-foreground">This browser does not support push notifications.</p>;
  }
  if (support === "install") {
    return (
      <div className="space-y-3">
        <p className="text-ui text-foreground">
          On an iPhone or iPad, add Reliant to your Home Screen, open it from there, and turn notifications on here. This
          needs iOS 16.4 or later.
        </p>
        <PushButton touch={touch} onClick={(event) => setSheetOpener(event.currentTarget)}>
          Show the steps
        </PushButton>
        {sheetOpener && <InstallSheet opener={sheetOpener} onClose={() => setSheetOpener(null)} />}
      </div>
    );
  }
  if (blocked) {
    return (
      <p className="text-ui text-foreground">
        Notifications from Reliant are blocked in this browser. Allow them for this site in the browser&apos;s or the
        phone&apos;s settings, then reload.
      </p>
    );
  }

  const turnOn = async () => {
    if (!userId) return;
    setBusy(true);
    setRefused(false);
    try {
      const subscription = await subscribeThisBrowser(vapidPublicKey);
      if (!subscription) {
        setRefused(true);
        return;
      }
      const { device } = await register.mutateAsync(registrationRequest(subscription, vapidPublicKey));
      if (device) writePushRecord({ userId, deviceId: device.id });
    } catch (error) {
      // Nothing may stay subscribed that the person cannot see in the list.
      await releaseThisDevice();
      void toast.error(error);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="space-y-2">
      <PushButton variant="primary" touch={touch} loading={busy} onClick={() => void turnOn()}>
        Turn on for this device
      </PushButton>
      {refused && (
        <p role="status" className="text-meta text-muted-foreground">
          The browser did not give permission, so nothing changed.
        </p>
      )}
    </div>
  );
}

function DeviceRow({ device, isThis, touch }: { device: PushDevice; isThis: boolean; touch: boolean }) {
  const remove = useRemovePushDevice();
  const test = useSendTestPush();
  const at = device.lastSentAt ?? device.createdAt;
  const when = at ? formatRelativeTime(timestampDate(at).toISOString()) : "";

  const onRemove = async () => {
    try {
      await remove.mutateAsync({ deviceId: device.id });
      if (isThis) await releaseThisDevice();
    } catch (error) {
      void toast.error(error);
    }
  };

  const onTest = async () => {
    try {
      const { outcome } = await test.mutateAsync({ deviceId: device.id });
      if (outcome === PushOutcome.ACCEPTED) {
        toast.success(`Test sent to ${device.label}. It should appear there in a moment.`);
      } else if (outcome === PushOutcome.GONE) {
        void toast.error(`${device.label} no longer accepts notifications, so it was removed. Turn them on there again.`);
      } else {
        void toast.error(`The test could not be sent to ${device.label}. Try again in a minute.`);
      }
    } catch (error) {
      void toast.error(error);
    }
  };

  return (
    <li className={cn("flex gap-x-4 gap-y-2 py-3", touch ? "flex-col" : "items-center justify-between")}>
      <div className="min-w-0">
        <p className="truncate text-ui text-foreground">
          {device.label}
          {isThis && <span className="text-muted-foreground"> (this device)</span>}
        </p>
        <p className="text-meta text-muted-foreground">{device.lastSentAt ? `Last notification ${when}` : `Added ${when}`}</p>
      </div>
      <div className="flex gap-2">
        <PushButton touch={touch} loading={test.isPending} aria-label={`Send test to ${device.label}`} onClick={() => void onTest()}>
          Send test
        </PushButton>
        <PushButton
          touch={touch}
          variant="ghost"
          loading={remove.isPending}
          aria-label={isThis ? "Turn off for this device" : `Remove ${device.label}`}
          onClick={() => void onRemove()}
        >
          {isThis ? "Turn off" : "Remove"}
        </PushButton>
      </div>
    </li>
  );
}

function PushButton({
  touch,
  variant = "outline",
  ...props
}: {
  touch: boolean;
  variant?: "primary" | "outline" | "ghost";
  loading?: boolean;
  children: string;
  "aria-label"?: string;
  onClick: (event: MouseEvent<HTMLButtonElement>) => void;
}) {
  return (
    <span className="forge-ui inline-flex">
      <Button type="button" variant={variant} className={touch ? "min-h-[44px]" : undefined} {...props} />
    </span>
  );
}
