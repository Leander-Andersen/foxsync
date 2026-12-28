// Releases without Windows programs (DESIGN section 107): "Linux only" beside such a version.
import { createContext } from "preact";
import { useContext } from "preact/hooks";

export const LinuxOnlyVersions = createContext<string[]>([]);

export function LinuxOnly({ v }: { v: string | null | undefined }) {
  const only = useContext(LinuxOnlyVersions);
  return v && only.includes(v) ? <span class="muted small"> Linux only</span> : null;
}
