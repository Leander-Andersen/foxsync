// The files a browser can download, as the server says it has them (DESIGN section 102.6). null: it has none, or cannot say.
import { useAsync } from "./store";

export interface InstallerFile {
  name: string;
  size: number;
  sha256: string;
  product_code?: string;
}

export interface Installers {
  version: string;
  files: Partial<Record<"windows.exe" | "windows.msi" | "windows-all-users.msi" | "linux-amd64.deb" | "linux-arm64.deb" | "linux-armhf.deb", InstallerFile>>;
}

export type InstallerKey = keyof Installers["files"];

export const installerUrl = (key: InstallerKey) => "/agent/setup/" + key;

export function useInstallers() {
  return useAsync<Installers | null>(async () => {
    try {
      const r = await fetch("/agent/setup/info.json?page", { cache: "no-store" });
      if (!r.ok) {
        await r.text(); // read to the end, or the request stays open
        return null;
      }
      const i = (await r.json()) as Installers;
      return i && typeof i.version === "string" && i.files ? i : null;
    } catch {
      return null;
    }
  }, []);
}

/** The link that asks an installed foxsync to connect (102.5): the bare host, never a name it would refuse. */
export function connectLink(host: string): string | null {
  return /^[a-z0-9.-]+(:[0-9]{1,5})?$/.test(host) ? "foxsync://connect/" + host : null;
}
