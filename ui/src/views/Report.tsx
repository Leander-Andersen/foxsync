// "Report a problem" (design section 122): two clicks for "just now", and nothing goes that cannot be looked at first.
import { useEffect, useState } from "preact/hooks";
import { ApiError } from "../backend";
import { reportApi, type ReportDraft, type ReportForm, type ReportInfo } from "../reportApi";
import { closeReport, openReport, subscribeReport, type ReportAsk, type ShownError } from "../reportOpen";
import { useRoute } from "../store";
import { Banner, Dialog, Spinner } from "../ui";

/** The window, wherever the program's pages are; the tray opens it with #/report. */
export function ReportHost() {
  const [ask, setAsk] = useState<ReportAsk>(null);
  useEffect(() => subscribeReport(setAsk), []);
  const route = useRoute();
  useEffect(() => {
    if (route.parts[0] !== "report") return;
    openReport();
    location.replace("#/");
  }, [route.parts[0]]);
  return ask ? <ReportDialog error={ask.error} /> : null;
}

function download(name: string, text: string): void {
  const url = URL.createObjectURL(new Blob([text], { type: "application/json" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

const codeOf = (e: unknown) => (e instanceof ApiError ? e.code : "");
function why(e: unknown): string {
  switch (codeOf(e)) {
    case "not_connected":
      return "This computer is not connected to a server.";
    case "server_old":
      return "The server is too old to take reports.";
    case "too_many_reports":
      return "10 reports a day is the most one computer can send.";
  }
  return (e as Error).message;
}

function ReportDialog({ error }: { error?: ShownError }) {
  const [info, setInfo] = useState<ReportInfo | null>(null);
  const [words, setWords] = useState("");
  const [when, setWhen] = useState<"now" | "hour" | "at">("now");
  const [at, setAt] = useState("");
  const [about, setAbout] = useState("");
  const [omit, setOmit] = useState(false);
  const [draft, setDraft] = useState<ReportDraft | null>(null);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState<string | null>(null);
  const [fileOnly, setFileOnly] = useState(false);
  const [done, setDone] = useState<string | null>(null);
  useEffect(() => {
    reportApi
      .info()
      .then((i) => {
        setInfo(i);
        if (!i.connected) setFileOnly(true);
      })
      .catch((e) => setFailed(why(e)));
  }, []);

  const form = (): ReportForm => ({ words, when: when === "at" ? at : when, about, omit_names: omit, error });
  const changed = () => (setDraft(null), setFailed(null));
  const run = async (fn: () => Promise<void>) => {
    setBusy(true);
    setFailed(null);
    try {
      await fn();
    } catch (e) {
      setFailed(why(e));
      if (codeOf(e) === "server_old" || codeOf(e) === "not_connected") setFileOnly(true);
    } finally {
      setBusy(false);
    }
  };
  const built = async () => {
    const d = draft ?? (await reportApi.preview(form()));
    setDraft(d);
    return d;
  };
  const send = () => run(async () => setDone(`Report ${(await reportApi.send({ id: (await built()).id })).number} is sent. Quote that number.`));
  const save = () =>
    run(async () => {
      const d = await built();
      download(d.file_name, d.text);
    });
  const later = () =>
    run(async () => {
      await reportApi.keep({ id: (await built()).id });
      setDone("The report is kept on this computer. Open Report a problem again to send it.");
    });
  const sendKept = () => run(async () => setDone(`Report ${(await reportApi.send({ kept: true })).number} is sent. Quote that number.`));
  const dropKept = () =>
    run(async () => {
      await reportApi.keep({ drop: true });
      setInfo(info && { ...info, kept: false });
    });
  const noTime = when === "at" && !at;

  if (done)
    return (
      <Dialog title="Report a problem" onClose={closeReport} footer={<button class="btn primary" onClick={closeReport}>Close</button>}>
        <p data-testid="report-done" role="status">
          {done}
        </p>
      </Dialog>
    );
  return (
    <Dialog
      title="Report a problem"
      onClose={closeReport}
      footer={
        <>
          <button class="btn" onClick={closeReport}>
            Cancel
          </button>
          {(fileOnly || failed) && (
            <button class="btn" disabled={busy || noTime} onClick={save} data-testid="report-save">
              Save as a file
            </button>
          )}
          {failed && info?.connected && (
            <button class="btn" disabled={busy || noTime} onClick={later} data-testid="report-later">
              Send it later
            </button>
          )}
          {!fileOnly && (
            <button class="btn primary" disabled={busy || noTime || !info} onClick={send} data-testid="report-send">
              {busy && <Spinner />} Send
            </button>
          )}
        </>
      }
    >
      <div class="report-form" data-testid="report-dialog">
        {info?.kept && (
          <Banner level="info" title="A report is waiting to be sent">
            <div class="btns">
              <button class="btn sm" disabled={busy || !info.connected} onClick={sendKept} data-testid="report-send-kept">
                Send it now
              </button>
              <button class="btn sm" disabled={busy} onClick={dropKept}>
                Throw it away
              </button>
            </div>
          </Banner>
        )}
        {error && (
          <p class="small muted wrapany" data-testid="report-error">
            With the error you saw: “{error.text}”
          </p>
        )}
        <label class="field">
          <span>What went wrong? (may be left empty)</span>
          <textarea class="input" rows={3} maxLength={4000} value={words} onInput={(e) => (setWords(e.currentTarget.value), changed())} />
        </label>
        <fieldset class="field">
          <legend>When?</legend>
          <div class="report-when">
            <label>
              <input type="radio" name="when" checked={when === "now"} onChange={() => (setWhen("now"), changed())} /> Just now
            </label>
            <label>
              <input type="radio" name="when" checked={when === "hour"} onChange={() => (setWhen("hour"), changed())} /> Within the last hour
            </label>
            <label>
              <input type="radio" name="when" checked={when === "at"} onChange={() => (setWhen("at"), changed())} /> Today at{" "}
              <input type="time" aria-label="Time it happened" value={at} onInput={(e) => (setAt(e.currentTarget.value), setWhen("at"), changed())} />
            </label>
          </div>
        </fieldset>
        {!!info?.about.length && (
          <label class="field">
            <span>Which browser or profile? (may be left open)</span>
            <select class="input" value={about} onChange={(e) => (setAbout(e.currentTarget.value), changed())}>
              <option value="">Not sure, or all of them</option>
              {info.about.map((a) => (
                <option key={a}>{a}</option>
              ))}
            </select>
          </label>
        )}
        <p class="small">
          foxsync adds what it knows about that time: its version and yours, the browsers, the state of the sync and its log. No passwords, keys, addresses of pages or titles.{" "}
          <strong>{fileOnly ? "Whoever you give the file to can read it" : "The server's administrator can read the report"}</strong>, unlike what you sync.
        </p>
        <label class="check">
          <input type="checkbox" checked={omit} onChange={(e) => (setOmit(e.currentTarget.checked), changed())} data-testid="report-omit" /> Leave out the names of my profiles and this computer
        </label>
        <p>
          <button class="btn sm" disabled={busy || noTime} onClick={() => run(async () => void (await built()))} data-testid="report-preview">
            See what is sent
          </button>
        </p>
        {draft && (
          <pre class="report-text" tabIndex={0} data-testid="report-text">
            {draft.text}
          </pre>
        )}
        {failed && (
          <div class="banner bad" role="alert" data-testid="report-failed">
            <div>
              <div class="t">{failed}</div>
            </div>
          </div>
        )}
      </div>
    </Dialog>
  );
}
