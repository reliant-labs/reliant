/**
 * Settings Synchronization Service
 * 
 * Synchronizes appearance settings between localStorage and the database.
 * Provides a unified interface for reading and writing settings with automatic
 * persistence to both storage layers.
 */

import { create } from "@bufbuild/protobuf";
import { SettingSchema, type Setting } from "../gen/reliant/v1/settings_pb";
import { deleteSetting as deleteStoredSetting, fetchSettings } from "../hooks/settings-queries";
import { onAccountChange } from "../lib/auth/accountScopedState";
import { currentSessionOwner, isCurrentSessionOwner, type SessionOwner } from "../lib/auth/sessionOwner";
import { waitForConfig } from "../lib/configReady";
import { logger } from "../lib/logger";
import { applyRootFontSize, DEFAULT_FONT_SIZE } from "../lib/rootFontSize";
import { COLOR_SCHEME_ATTR, DEFAULT_COLOR_SCHEME, DEFAULT_COLOR_SCHEME_ATTR } from "../lib/forgeTokens";
import { applyThemeMode, parseThemeMode } from "../lib/themeMode";

// Setting key prefixes for organization
export const SETTINGS_KEYS = {
  // Theme settings
  THEME: "appearance.theme",
  COLOR_SCHEME: "appearance.colorScheme",
  
  // File browser
  SHOW_HIDDEN_FILES: "appearance.showHiddenFiles",
  
  // Fonts
  FONT: "appearance.font",
  CHAT_FONT: "appearance.chatFont",
  EDITOR_FONT: "appearance.editorFont",
  FONT_SIZE: "appearance.fontSize",
  
  // Monaco editor settings (stored as JSON)
  EDITOR_SETTINGS: "appearance.editorSettings",

  // Tool call display settings
  TOOL_COLLAPSE_DEFAULTS: "toolcalls.collapseDefaults",
  
  // Workflow viewer settings
  WORKFLOW_VIEWER_DEFAULT_MODE: "appearance.workflowViewerDefaultMode",
  
  // Spawn display settings
  SPAWN_DISPLAY_MODE: "appearance.spawnDisplayMode",

  // Chat timeline display settings
  /**
   * @deprecated The retired "Chat density" setting (compact, card, minimal).
   * The chat has one look now, and this client never reads the key: every
   * stored value, and none, renders the same. It stays here, synced as the
   * opaque string it always was, so an older desktop build (which carries its
   * own bundle) can still read and write it. Remove it only in a major.
   */
  CHAT_TIMELINE_VARIANT: "appearance.chatTimelineVariant",
  CHAT_THREAD_MODE: "appearance.chatThreadMode",
  
  // Notification settings
  NOTIFICATIONS_ENABLED: "notifications.enabled",
  NOTIFICATIONS_SOUND_ENABLED: "notifications.soundEnabled",
  NOTIFICATIONS_WHEN_UNFOCUSED: "notifications.whenUnfocused",
  NOTIFICATIONS_WHEN_DIFFERENT_CHAT: "notifications.whenDifferentChat",
  NOTIFICATIONS_ALWAYS: "notifications.always",
} as const;

export type SettingKey = typeof SETTINGS_KEYS[keyof typeof SETTINGS_KEYS];

/**
 * Settings synchronization service
 */
export class SettingsSyncService {
  private syncInProgress = new Set<string>();
  private initialized = false;
  private settingsAppliedToDOM = false;
  private settingsCache = new Map<string, Setting>();
  private initPromise: Promise<void> | null = null;
  // Bumped by reset(): a load started for the previous user drops its answer
  // instead of filling the next user's cache with that user's settings.
  private generation = 0;
  private initListeners = new Set<() => void>();
  // The user's own settings (no project's) as the startup load answered, for
  // userSettingAtStartup. Null until that load succeeded.
  private startup: { owner: SessionOwner; at: number; values: Map<string, string> } | null = null;

  /**
   * Initialize the settings sync service by loading all settings from the database
   */
  async initialize(): Promise<void> {
    if (this.initialized) {
      return;
    }
    if (this.initPromise) {
      return this.initPromise;
    }
    this.initPromise = this.doInitialize();
    return this.initPromise;
  }

  /**
   * Forget the signed-in user's settings (an identity change: authStore).
   *
   * The cache is per user: readSetting() serves straight from it once
   * initialized, so without this the next user reads the previous one's
   * settings (the onboarding checklist's welcome/completion/dismissal among
   * them) and initialize() never loads theirs.
   */
  reset(): void {
    this.generation++;
    this.settingsCache.clear();
    this.startup = null;
    this.initialized = false;
    this.initPromise = null;
    this.settingsAppliedToDOM = false;
  }

  private async doInitialize(): Promise<void> {
    const startedIn = this.generation;
    const owner = currentSessionOwner();

    const attemptLoad = async (retryCount = 0): Promise<void> => {
      try {
        // Fetch all appearance settings from the database (via gRPC)
        logger.info('[SettingsSync] Fetching settings from database...');
        const at = Date.now();
        const response = await fetchSettings();
        if (startedIn !== this.generation) return;
        
        const settings = response.settings || [];
        logger.info(`[SettingsSync] Received ${settings.length} total settings from database`);
        
        // Cache ALL settings in memory
        for (const setting of settings) {
          this.settingsCache.set(setting.key, setting);
        }
        this.startup = {
          owner,
          at,
          values: new Map(settings.filter((s) => !s.projectId).map((s) => [s.key, s.value])),
        };
        logger.info(`[SettingsSync] Cached ${this.settingsCache.size} settings in memory`);

        // Load appearance/toolcalls/notifications settings into localStorage (don't trigger sync back to DB)
        let loadedCount = 0;
        const appearanceSettings: string[] = [];
        for (const setting of settings) {
          if (setting.key.startsWith("appearance.") || setting.key.startsWith("toolcalls.") || setting.key.startsWith("notifications.")) {
            this.syncInProgress.add(setting.key);
            try {
              const oldValue = localStorage.getItem(setting.key);
              localStorage.setItem(setting.key, setting.value);
              loadedCount++;
              if (oldValue !== setting.value) {
                logger.debug(`[SettingsSync] Updated localStorage: ${setting.key} = "${setting.value}" (was: "${oldValue}")`);
              } else {
                logger.debug(`[SettingsSync] Loaded setting: ${setting.key} = "${setting.value}"`);
              }
              if (setting.key.startsWith("appearance.")) {
                appearanceSettings.push(setting.key);
              }
            } catch (error) {
              logger.error(`Failed to load setting ${setting.key} into localStorage:`, error);
            } finally {
              this.syncInProgress.delete(setting.key);
            }
          }
        }

        this.initialized = true;
        // Only the appearance/toolcalls/notifications keys are mirrored into
        // localStorage; the rest stay in the cache above. Say both numbers, or
        // "Received 6" followed by "loaded 0" reads like a failure.
        logger.info(
          `[SettingsSync] ✅ Applied ${loadedCount} of ${settings.length} settings to localStorage (appearance/toolcalls/notifications)`,
        );
        if (appearanceSettings.length > 0) {
          logger.info(`[SettingsSync] Appearance settings found: ${appearanceSettings.join(', ')}`);
        } else {
          // The normal case for a user who never changed an appearance
          // setting, so not a warning.
          logger.info(`[SettingsSync] No saved appearance settings; keeping localStorage/default values`);
        }
      } catch (error) {
        if (startedIn !== this.generation) return;
        const errorMessage = error instanceof Error ? error.message : String(error);
        
        // Retry on network/gRPC errors - these often happen if gRPC isn't ready yet
        const errorString = String(error);
        const isNetworkError = errorMessage.includes('Failed to fetch') || 
                               errorMessage.includes('fetch') ||
                               errorString.includes('Failed to fetch') ||
                               errorMessage.includes('not ready') ||
                               errorMessage.includes('NetworkError');
        
        if (isNetworkError && retryCount < 5) {
          const delay = Math.min(1000 * (retryCount + 1), 3000); // 1s, 2s, 3s, 3s, 3s
          logger.warn(`[SettingsSync] Network/gRPC error (attempt ${retryCount + 1}/5), waiting ${delay}ms and retrying...`, errorMessage);
          try {
            await waitForConfig(5000);
            await new Promise(resolve => setTimeout(resolve, delay));
            if (startedIn !== this.generation) return;
            return attemptLoad(retryCount + 1);
          } catch (configErr) {
            logger.error('[SettingsSync] Config wait failed:', configErr);
          }
        }
        
        if (startedIn !== this.generation) return;
        logger.error("[SettingsSync] Failed to initialize after retries:", errorMessage);
        logger.warn("[SettingsSync] Continuing with localStorage-only mode - settings may not persist across restarts");
        // Continue with localStorage-only mode on error
        // This allows the app to work even if database is unavailable
        this.initialized = true;
      }
    };
    
    await attemptLoad();
    // A load reset() superseded initialized nothing: its listeners wait for
    // the next user's load.
    if (startedIn === this.generation) this.notifyInitialized();
  }

  /**
   * Run `listener` once initialization has completed — immediately if it
   * already has. Returns an unsubscribe.
   *
   * Initialization happens after sign-in (AuthInitializer), well after the
   * app's first render, so a reader that only checks isInitialized() on mount
   * always finds it false. This is how such a reader waits without polling,
   * and without starting the authenticated ListSettings itself (initialize()
   * would, even on the sign-in screen).
   */
  onInitialized(listener: () => void): () => void {
    if (this.initialized) {
      listener();
      return () => {};
    }
    this.initListeners.add(listener);
    return () => {
      this.initListeners.delete(listener);
    };
  }

  private notifyInitialized(): void {
    const listeners = [...this.initListeners];
    this.initListeners.clear();
    for (const listener of listeners) {
      try {
        listener();
      } catch (error) {
        logger.error("[SettingsSync] Initialization listener failed:", error);
      }
    }
  }

  /**
   * Set a setting value and sync to both localStorage and database
   */
  async setSetting(key: SettingKey, value: string): Promise<void> {
    // Prevent recursive sync
    if (this.syncInProgress.has(key)) {
      return;
    }

    this.syncInProgress.add(key);

    try {
      // Save to localStorage first (synchronous, immediate)
      localStorage.setItem(key, value);

      // Update in-memory cache
      this.updateCache(key, value);

      // Then sync to database (asynchronous)
      await this.syncToDatabase(key, value);
    } catch (error) {
      console.error(`[SettingsSync] Failed to set setting ${key}:`, error);
      throw error;
    } finally {
      this.syncInProgress.delete(key);
    }
  }

  /**
   * Write a setting only if it differs from what is already stored.
   *
   * Returns whether a write was issued, so callers can skip the
   * "something changed" event too.
   *
   * The settings panels seed a `useState` from storage on mount and write it
   * back from an effect keyed on that state, so simply OPENING a panel
   * re-saved every preference the user had not touched. When the value read at
   * mount was stale, re-saving it gave the stale value the newest timestamp
   * and it won the next load — a chosen font size would silently revert.
   * Comparing first makes those effects idempotent.
   */
  async setSettingIfChanged(key: SettingKey, value: string): Promise<boolean> {
    if (this.getSetting(key, "") === value) return false;
    await this.setSetting(key, value);
    return true;
  }

  /**
   * Get a setting value (reads from localStorage)
   */
  getSetting(key: SettingKey, defaultValue: string = ""): string {
    try {
      return localStorage.getItem(key) || defaultValue;
    } catch (error) {
      console.error(`[SettingsSync] Failed to get setting ${key}:`, error);
      return defaultValue;
    }
  }

  /**
   * Set a JSON setting (object/array)
   */
  async setJSONSetting<T>(key: SettingKey, value: T): Promise<void> {
    const jsonString = JSON.stringify(value);
    await this.setSetting(key, jsonString);
  }

  /**
   * Get a JSON setting (object/array)
   */
  getJSONSetting<T>(key: SettingKey, defaultValue: T): T {
    try {
      const value = localStorage.getItem(key);
      if (!value) {
        return defaultValue;
      }
      return JSON.parse(value) as T;
    } catch (error) {
      console.error(`[SettingsSync] Failed to get JSON setting ${key}:`, error);
      return defaultValue;
    }
  }

  /**
   * Delete a setting from both localStorage and database
   */
  async deleteSetting(key: SettingKey): Promise<void> {
    try {
      // Remove from localStorage
      localStorage.removeItem(key);

      // Remove from in-memory cache
      this.removeFromCache(key);

      // Remove from database (via gRPC)
      await deleteStoredSetting(key);
    } catch (error) {
      console.error(`[SettingsSync] Failed to delete setting ${key}:`, error);
      throw error;
    }
  }

  /**
   * Sync a setting to the database (via gRPC)
   * Uses optimistic create-first approach to avoid 404 errors on GET
   */
  private async syncToDatabase(key: string, value: string): Promise<void> {
    // Routed through upsertStringSetting so appearance writes get the same
    // per-tick coalescing and signed-out gating as every other setting write.
    // Opening a settings panel writes several keys at once; each used to be
    // its own upsert RPC.
    //
    // The write is still an upsert server-side (see the ON CONFLICT note in
    // queries/settings.sql), which is what fixed the duplicate-row bug where a
    // stale row could win the next load and revert a chosen font size.
    //
    // Imported lazily: settingsPersistence imports this module, so a static
    // import here would be a cycle.
    try {
      const { upsertStringSetting } = await import("../lib/settingsPersistence");
      await upsertStringSetting(key, value);
      logger.debug(`[SettingsSync] Persisted setting: ${key} = ${value}`);
    } catch (error) {
      logger.error(`[SettingsSync] ❌ Failed to sync ${key} to database:`, error);
      // Don't throw - localStorage update succeeded, DB sync is best-effort
      // But log it so we can see if settings aren't being persisted
    }
  }

  /**
   * Batch load multiple settings from database (via gRPC)
   */
  async loadSettings(keys: SettingKey[]): Promise<Record<string, string>> {
    const result: Record<string, string> = {};

    try {
      const response = await fetchSettings();
      
      const settings = response.settings || [];
      
      for (const setting of settings) {
        if (keys.includes(setting.key as SettingKey)) {
          result[setting.key] = setting.value;
        }
      }
    } catch (error) {
      console.error("[SettingsSync] Failed to load settings:", error);
    }

    return result;
  }

  /**
   * Check if the service is initialized
   */
  isInitialized(): boolean {
    return this.initialized;
  }

  /**
   * Wait for initialization to complete. Resolves immediately if already initialized.
   */
  async waitForInit(): Promise<void> {
    if (this.initialized) return;
    if (this.initPromise) return this.initPromise;
  }

  /**
   * Get a setting from the in-memory cache (populated by ListSettings on init).
   * Returns null if the key is not in the cache or the cache isn't ready.
   */
  getSettingFromCache(key: string): Setting | null {
    return this.settingsCache.get(key) ?? null;
  }

  /**
   * The user's setting as the server answered at startup, kept current with
   * this tab's writes, and when it was asked. Null when that load failed or has
   * not answered, or was another account's: never "nothing stored".
   */
  userSettingAtStartup(key: string): { value: string | undefined; at: number } | null {
    if (!this.startup || !isCurrentSessionOwner(this.startup.owner)) return null;
    return { value: this.startup.values.get(key), at: this.startup.at };
  }

  /**
   * Update the in-memory cache entry for a setting (called after writes).
   */
  updateCache(key: string, value: string): void {
    this.startup?.values.set(key, value);
    const existing = this.settingsCache.get(key);
    const now = new Date().toISOString();
    this.settingsCache.set(
      key,
      existing
        ? { ...existing, value, updatedAt: now }
        : create(SettingSchema, { key, value, valueType: "string", createdAt: now, updatedAt: now }),
    );
  }

  /**
   * Remove a setting from the in-memory cache.
   */
  removeFromCache(key: string): void {
    this.startup?.values.delete(key);
    this.settingsCache.delete(key);
  }

  /**
   * Apply all appearance settings to the DOM immediately
   * This should be called right after initialize() to ensure settings are visible on startup
   */
  applyAppearanceSettingsToDOM(): void {
    if (!this.initialized) {
      logger.warn('[SettingsSync] Cannot apply settings - not initialized yet');
      return;
    }

    // Check if we have any appearance settings in localStorage
    // If initialization failed, we might only have defaults
    const hasTheme = localStorage.getItem(SETTINGS_KEYS.THEME);
    const hasColorScheme = localStorage.getItem(SETTINGS_KEYS.COLOR_SCHEME);
    
    if (!hasTheme && !hasColorScheme) {
      // A user who never picked a theme has neither: not a warning. A failed
      // database load is logged where it fails, in initialize().
      logger.debug('[SettingsSync] No theme or color scheme saved - using defaults');
    }


    const COLOR_SCHEME_MAP = COLOR_SCHEME_ATTR;

    // Apply theme mode: light, dark, or the system's (also when unset).
    const theme = this.getSetting(SETTINGS_KEYS.THEME, "");
    logger.info(`[SettingsSync] Applying theme: "${theme || "system"}" (from localStorage)`);
    applyThemeMode(parseThemeMode(theme));

    // Apply color scheme
    const colorScheme = this.getSetting(SETTINGS_KEYS.COLOR_SCHEME, DEFAULT_COLOR_SCHEME);
    const colorSchemeAttr = COLOR_SCHEME_MAP[colorScheme] || DEFAULT_COLOR_SCHEME_ATTR;
    logger.info(`[SettingsSync] Applying color scheme: "${colorScheme}" -> "${colorSchemeAttr}"`);
    document.documentElement.setAttribute("data-color-scheme", colorSchemeAttr);

    // Apply font settings
    const font = this.getSetting(SETTINGS_KEYS.FONT, "default");
    const chatFont = this.getSetting(SETTINGS_KEYS.CHAT_FONT, "default");
    const editorFont = this.getSetting(SETTINGS_KEYS.EDITOR_FONT, "default");
    const fontSize = this.getSetting(SETTINGS_KEYS.FONT_SIZE, DEFAULT_FONT_SIZE);

    logger.info(`[SettingsSync] Applying fonts: font="${font}", chatFont="${chatFont}", editorFont="${editorFont}", fontSize="${fontSize}"`);

    document.documentElement.dataset.font = font;
    document.documentElement.dataset.chatFont = chatFont;
    document.documentElement.dataset.editorFont = editorFont;
    applyRootFontSize(fontSize);

    this.settingsAppliedToDOM = true;
    
    // Verify settings were actually applied
    const appliedTheme = document.documentElement.classList.contains('dark') ? 'dark' : 'light';
    const appliedColorScheme = document.documentElement.getAttribute('data-color-scheme');
    const appliedFont = document.documentElement.dataset.font;
    
    logger.info('[SettingsSync] ✅ Appearance settings applied to DOM', {
      theme: appliedTheme,
      colorScheme: appliedColorScheme,
      font: appliedFont,
      fontSize: document.documentElement.style.fontSize
    });
    
    // Double-check: if settings don't match what we tried to apply, log a warning
    if (theme && theme !== appliedTheme) {
      logger.warn(`[SettingsSync] ⚠️ Theme mismatch! Tried to apply "${theme}" but DOM shows "${appliedTheme}"`);
    }
    if (colorSchemeAttr !== appliedColorScheme) {
      logger.warn(`[SettingsSync] ⚠️ Color scheme mismatch! Tried to apply "${colorSchemeAttr}" but DOM shows "${appliedColorScheme}"`);
    }
  }

  /**
   * Check if settings have been applied to the DOM
   */
  hasAppliedSettingsToDOM(): boolean {
    return this.settingsAppliedToDOM;
  }
}

// Export singleton instance
export const settingsSync = new SettingsSyncService();
// Emptied in the same synchronous step as an account change (store/authStore).
onAccountChange(() => settingsSync.reset());