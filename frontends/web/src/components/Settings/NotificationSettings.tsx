import { useEffect } from "react";
import { Volume2, VolumeX, AlertTriangle, CheckCircle, XCircle, AppWindow, MessageSquare, BellRing } from "lucide-react";
import ToggleSwitch from "../forge-ui/toggle_switch";
import { useNotificationStore, getNotificationSoundOptions } from "../../store/notificationStore";
import { showTestNotification } from "../../lib/notifications";
import { SettingsPageHeader } from "./SettingsPageHeader";
import { PushDevices } from "../Push/PushDevices";
import { useInboxPreferences, useUpdateInboxPreferences, type InboxPreferences } from "../../hooks/settings-queries";
import { toast } from "../../lib/toast-manager";

/**
 * What the Inbox lists beyond what needs you (both off by default). Stored
 * per person on the server (UpdatePreferences), so every device's Inbox
 * follows them; ListInbox applies them.
 */
export function InboxFilterSettings() {
  const { data } = useInboxPreferences();
  const update = useUpdateInboxPreferences();
  const set = (prefs: Partial<InboxPreferences>) => {
    update.mutateAsync(prefs).catch((error: unknown) => void toast.error(error));
  };
  return (
    <div className="space-y-4 rounded-lg border border-border bg-card p-4" data-testid="inbox-filter-settings">
      <div>
        <h3 className="text-sm font-semibold text-foreground">Inbox</h3>
        <p className="mt-0.5 text-xs text-muted-foreground">
          The Inbox lists what needs you. These add what usually does not.
        </p>
      </div>
      <div className="flex items-start justify-between">
        <div className="flex-1 pr-4">
          <span className="text-sm">Show machine housekeeping in the Inbox</span>
          <p className="mt-0.5 text-xs text-muted-foreground">
            Storage, worktree clean-up and reclaim proposals. Off, they are on each sandbox&apos;s page in Agent sandboxes.
          </p>
        </div>
        <ToggleSwitch
          checked={data.showHousekeeping}
          onChange={(checked) => set({ showHousekeeping: checked })}
          ariaLabel="Show machine housekeeping in the Inbox"
          size="lg"
          className="forge-ui"
        />
      </div>
      <div className="flex items-start justify-between">
        <div className="flex-1 pr-4">
          <span className="text-sm">Show every automation failure</span>
          <p className="mt-0.5 text-xs text-muted-foreground">
            Off, the Inbox shows an automation when it starts failing after being healthy; one that keeps failing stays on
            the Automations page.
          </p>
        </div>
        <ToggleSwitch
          checked={data.showEveryAutomationFailure}
          onChange={(checked) => set({ showEveryAutomationFailure: checked })}
          ariaLabel="Show every automation failure"
          size="lg"
          className="forge-ui"
        />
      </div>
    </div>
  );
}

export function NotificationSettings() {
  const {
    notificationsEnabled,
    soundEnabled,
    notifyWhenUnfocused,
    notifyWhenDifferentChat,
    notifyAlways,
    permission,
    isSupported,
    initialized,
    initialize,
    setNotificationsEnabled,
    setSoundEnabled,
    setNotifyWhenUnfocused,
    setNotifyWhenDifferentChat,
    setNotifyAlways,
    requestPermission,
    refreshPermission,
  } = useNotificationStore();

  // Initialize on mount
  useEffect(() => {
    initialize();
  }, [initialize]);

  // Refresh permission status periodically (in case user changes it in system settings)
  useEffect(() => {
    const interval = setInterval(refreshPermission, 5000);
    return () => clearInterval(interval);
  }, [refreshPermission]);

  // Handle enabling notifications (request permission if needed)
  const handleEnableNotifications = async (enabled: boolean) => {
    if (enabled && permission === "default") {
      // Request permission first
      const newPermission = await requestPermission();
      if (newPermission === "granted") {
        await setNotificationsEnabled(true);
      }
      // If denied, don't enable
    } else if (enabled && permission === "denied") {
      // Can't enable if permission was denied - show instructions
      // Just set the preference, the UI will show the warning
      await setNotificationsEnabled(true);
    } else {
      await setNotificationsEnabled(enabled);
    }
  };

  // Handle test notification
  const handleTestNotification = async () => {
    try {
      const soundOptions = await getNotificationSoundOptions();
      showTestNotification(soundOptions);
    } catch (error) {
      console.error("Failed to get notification sound options:", error);
      // Still try to show notification with default options
      showTestNotification();
    }
  };

  // Permission status indicator
  const renderPermissionStatus = () => {
    if (!isSupported) {
      return (
        <div className="flex items-center gap-2 text-warning-ink">
          <AlertTriangle className="w-4 h-4" />
          <span className="text-sm">Notifications not supported in this browser</span>
        </div>
      );
    }

    switch (permission) {
      case "granted":
        return (
          <div className="flex items-center gap-2 text-success-ink">
            <CheckCircle className="w-4 h-4" />
            <span className="text-sm font-medium">Permission granted</span>
          </div>
        );
      case "denied":
        return (
          <div className="flex items-center gap-2 text-destructive-ink">
            <XCircle className="w-4 h-4" />
            <span className="text-sm">Permission denied - enable in system settings</span>
          </div>
        );
      default:
        return (
          <div className="flex items-center gap-2 text-muted-foreground">
            <AlertTriangle className="w-4 h-4" />
            <span className="text-sm">Permission not requested yet</span>
          </div>
        );
    }
  };

  if (!initialized) {
    return (
      <div className="space-y-6">
        <SettingsPageHeader
        title="Notifications"
        description="Get an alert when an agent finishes or needs your approval, so you can work in another window. Choose when alerts appear and whether they play a sound."
      />
        <p className="text-sm text-muted-foreground">Loading...</p>
      </div>
    );
  }

  return (
    <div className="space-y-6">
      <SettingsPageHeader
        title="Notifications"
        description="Get an alert when an agent finishes or needs your approval, so you can work in another window. Choose when alerts appear and whether they play a sound."
      />

      <div className="space-y-4">
        {/* Permission Status */}
        <div className="p-4 rounded-lg border border-border bg-card">
          <div className="flex items-center justify-between">
            <div>
              <h3 className="text-sm font-medium mb-1">Browser Permission</h3>
              {renderPermissionStatus()}
            </div>
            {permission === "default" && isSupported && (
              <button
                onClick={() => requestPermission()}
                className="px-3 py-1.5 text-sm bg-primary text-primary-foreground rounded-md hover:bg-primary/90 transition-colors"
              >
                Request Permission
              </button>
            )}
          </div>
        </div>

        {/* Notifications Toggle */}
        <div className="flex items-start justify-between p-4 rounded-lg border border-border bg-card">
          <div className="flex-1 pr-4">
            <h3 className="text-sm font-medium mb-1">Desktop Notifications</h3>
            <p className="text-xs text-muted-foreground">
              Show OS notifications when workflows complete or need approval.
            </p>
          </div>
          <ToggleSwitch
            checked={notificationsEnabled}
            onChange={handleEnableNotifications}
            ariaLabel={`${notificationsEnabled ? "Disable" : "Enable"} notifications`}
            disabled={!isSupported}
            size="lg"
            className="forge-ui"
          />
        </div>

        {/* Warning if enabled but permission denied */}
        {notificationsEnabled && permission === "denied" && (
          <div className="flex items-start gap-3 p-4 border border-destructive/40 bg-destructive/10 rounded-lg">
            <XCircle className="w-5 h-5 text-destructive-ink flex-shrink-0 mt-0.5" />
            <div className="flex-1">
              <p className="text-sm text-foreground font-medium mb-1">
                Permission Required
              </p>
              <p className="text-xs text-muted-foreground">
                Notification permission was denied. To enable notifications, you need to allow them in your browser or system settings, then refresh this page.
              </p>
            </div>
          </div>
        )}

        {/* When to Notify Section */}
        {notificationsEnabled && permission === "granted" && (
          <div className="p-4 rounded-lg border border-border bg-card space-y-4">
            <h3 className="text-sm font-semibold text-foreground">When to Notify</h3>
            
            {/* Notify when app is unfocused */}
            <div className="flex items-start justify-between">
              <div className="flex-1 pr-4">
                <div className="flex items-center gap-2 mb-1">
                  <AppWindow className="w-4 h-4 text-muted-foreground" />
                  <span className="text-sm">When app is in background</span>
                </div>
                <p className="text-xs text-muted-foreground mt-0.5 pl-6">
                  Notify when Reliant window is not focused (you're in another app)
                </p>
              </div>
              <ToggleSwitch
                checked={notifyWhenUnfocused}
                onChange={setNotifyWhenUnfocused}
                ariaLabel="Notify when unfocused"
                disabled={notifyAlways}
                size="lg"
                className="forge-ui"
              />
            </div>

            {/* Notify when in different chat */}
            <div className="flex items-start justify-between">
              <div className="flex-1 pr-4">
                <div className="flex items-center gap-2 mb-1">
                  <MessageSquare className="w-4 h-4 text-muted-foreground" />
                  <span className="text-sm">When viewing a different chat</span>
                </div>
                <p className="text-xs text-muted-foreground mt-0.5 pl-6">
                  Notify when a background chat completes while you're in another chat
                </p>
              </div>
              <ToggleSwitch
                checked={notifyWhenDifferentChat}
                onChange={setNotifyWhenDifferentChat}
                ariaLabel="Notify when in different chat"
                disabled={notifyAlways}
                size="lg"
                className="forge-ui"
              />
            </div>

            {/* Always notify */}
            <div className="flex items-start justify-between">
              <div className="flex-1 pr-4">
                <div className="flex items-center gap-2 mb-1">
                  <BellRing className="w-4 h-4 text-muted-foreground" />
                  <span className="text-sm">Always notify</span>
                </div>
                <p className="text-xs text-muted-foreground mt-0.5 pl-6">
                  Always show notifications, even when viewing the active chat
                </p>
              </div>
              <ToggleSwitch
                checked={notifyAlways}
                onChange={setNotifyAlways}
                ariaLabel="Always notify"
                size="lg"
                className="forge-ui"
              />
            </div>
          </div>
        )}

        {/* Sound Settings */}
        <div className="border-t border-border/30 pt-5 mt-5"></div>
        <div className="flex items-start justify-between p-4 rounded-lg border border-border bg-card">
          <div className="flex-1 pr-4">
            <div className="flex items-center gap-2 mb-1">
              {soundEnabled ? (
                <Volume2 className="w-4 h-4 text-muted-foreground" />
              ) : (
                <VolumeX className="w-4 h-4 text-muted-foreground" />
              )}
              <h3 className="text-sm font-medium">Notification Sound</h3>
            </div>
            <p className="text-xs text-muted-foreground">
              Play the system notification sound when notifications appear.
            </p>
          </div>
          <ToggleSwitch
            checked={soundEnabled}
            onChange={setSoundEnabled}
            ariaLabel={`${soundEnabled ? "Disable" : "Enable"} sound`}
            size="lg"
            className="forge-ui"
          />
        </div>

        {/* Test Notification Button */}
        <div className="p-4 rounded-lg border border-border bg-card">
          <div className="flex items-center justify-between">
            <div>
              <h3 className="text-sm font-medium mb-1">Test Notification</h3>
              <p className="text-xs text-muted-foreground">
                Send a test notification to verify your settings.
              </p>
            </div>
            <button
              onClick={handleTestNotification}
              disabled={!isSupported || permission !== "granted"}
              className="px-3 py-1.5 text-sm bg-secondary text-secondary-foreground rounded-md hover:bg-secondary/80 transition-colors disabled:opacity-50 disabled:cursor-not-allowed"
            >
              Send Test
            </button>
          </div>
        </div>

        {/* Information notice */}
        <div className="border-t border-border/30 pt-5 mt-5"></div>
        <div className="p-4 rounded-lg border border-border/60 bg-background">
          <p className="text-xs text-muted-foreground mb-2">
            <strong className="text-foreground">What triggers notifications?</strong>
          </p>
          <ul className="text-xs text-muted-foreground list-disc list-inside space-y-1">
            <li>Workflow completes (LLM finishes responding)</li>
            <li>Approval required (tool needs your permission)</li>
          </ul>
          <p className="text-xs text-muted-foreground mt-3">
            Notifications use your system's default sound. You can change the sound in your OS notification settings.
          </p>
        </div>

        <div className="border-t border-border/30 pt-5 mt-5"></div>
        <PushDevices className="rounded-lg border border-border bg-card p-4" />
        <InboxFilterSettings />
      </div>
    </div>
  );
}