// The first-run flow, as pure logic. The page renders the step.

export type Step = "noaccount" | "unsupported" | "install" | "enable" | "denied" | "scan" | "paired";

export type Env = {
  hasAccount: boolean; // the build has NATS creds
  supported: boolean; // service worker, Notification and PushManager exist
  ios: boolean;
  installed: boolean; // runs from the Home Screen
  permission: NotificationPermission;
  paired: boolean;
};

// startStep picks the step the page opens on. On iOS the install step comes
// first and shows nothing else. Elsewhere the install is optional.
export function startStep(e: Env): Step {
  if (!e.hasAccount) return "noaccount";
  if (e.paired) return "paired";
  if (e.ios && !e.installed) return "install";
  if (!e.supported) return "unsupported";
  if (e.permission === "denied") return "denied";
  if (e.permission === "default") return "enable";
  return "scan";
}

export function isIos(ua: string, maxTouchPoints: number): boolean {
  return /iPad|iPhone|iPod/.test(ua) || (/Macintosh/.test(ua) && maxTouchPoints > 1);
}

export function deviceName(ua: string, ios: boolean): string {
  if (/iPad/.test(ua)) return "iPad";
  if (ios) return "iPhone";
  if (/Android/.test(ua)) return "Android phone";
  return "Phone";
}
