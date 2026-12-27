// Admin, Mail with the second way of sending (smtp2go API) at 360 and 1280 px. Driven by agent/scripts/e2e-mail.sh;
// smtp2go is made up (fakesmtp2go.mjs) and no SMTP server is reached.
import { api, done, expect, field, open, save, shot, sql, step, testButton } from "./maillib.mjs";

const KEY = "api-" + "0123456789abcdef".repeat(2);
const FAKE = process.env.ML_FAKE;
const seen = async () => (await fetch(FAKE + "/seen")).json();
const answer = (a) => fetch(FAKE + "/answer", { method: "PUT", body: a ? JSON.stringify(a) : "" });
const way = (page, name) => page.getByRole("radio", { name });
// by their hints: the label of each holds its hint too
const apiKey = (page) => page.locator('input[aria-describedby="mail-key-hint"]');
const password = (page) => page.locator('input[aria-describedby="mail-password-hint"]');

for (const width of [360, 1280]) {
  const at = (m) => `${width} px: ${m}`;
  sql("DELETE FROM mail_settings");
  sql("DELETE FROM invites");
  sql("DELETE FROM mail_sends");
  sql("DELETE FROM audit_log WHERE action = 'mail.test'");
  await answer(null);
  const before = (await seen()).length;
  const page = await open(width);

  await step(at("the choice comes first, and only the chosen way's fields are there"), async () => {
    expect(await way(page, "SMTP (any provider)").isChecked(), "SMTP is not the first choice");
    await field(page, "Server").waitFor();
    expect((await apiKey(page).count()) === 0, "an API key field with SMTP");
    await way(page, "smtp2go API").check();
    await apiKey(page).waitFor();
    for (const name of ["Server", "User name"]) expect((await page.getByLabel(name, { exact: true }).count()) === 0, `${name} with the API`);
    expect((await password(page).count()) === 0, "a password field with the API");
    expect((await page.getByRole("radio", { name: "465," }).count()) === 0, "a port with the API");
    expect((await page.getByLabel("Region").inputValue()) === "eu", "the EU is not chosen");
    await page.getByRole("heading", { name: "smtp2go" }).waitFor();
    expect((await page.getByRole("heading", { name: "Microsoft 365" }).count()) === 0, "SMTP advice with the API");
    await shot(page, "api-empty", width);
  });
  await step(at("what is not a key is refused"), async () => {
    await apiKey(page).fill("my password");
    await field(page, "Sender address").fill("foxsync@example.org");
    await save(page).click();
    await page.getByRole("alert").getByText("That is not an smtp2go API key").waitFor();
  });
  await step(at("saved: the key is not shown again, and who to ask is kept"), async () => {
    await apiKey(page).fill(KEY);
    await page.getByLabel("Who to ask", { exact: false }).fill("helpdesk@example.org");
    await page.getByText("Questions? Ask helpdesk@example.org.").waitFor();
    await save(page).click();
    await page.getByPlaceholder("Saved, type a new one to change it").waitFor();
    expect((await apiKey(page).inputValue()) === "", "the key field is not empty");
    expect(!(await page.content()).includes(KEY.slice(4)), "the key is in the page");
    expect(await way(page, "smtp2go API").isChecked(), "the way was not saved");
    expect((await page.getByLabel("Who to ask", { exact: false }).inputValue()) === "helpdesk@example.org", "who to ask is gone");
    await shot(page, "api-saved", width);
  });
  await step(at("a test mail goes to smtp2go with the key"), async () => {
    await testButton(page).click();
    await page.getByText("Test mail sent").waitFor();
    await page.getByText("smtp2go took it for").waitFor();
    const s = (await seen()).slice(before);
    expect(s.length === 1 && s[0].path === "/v3/email/send" && s[0].key === KEY, "not what was expected: " + JSON.stringify(s.map((x) => x.path)));
    expect(s[0].body.to.join() === "admin@example.org", "to " + s[0].body.to);
    await page.getByText("Last test worked").waitFor();
    await shot(page, "api-test-worked", width);
  });
  await step(at("a refused key says what to do"), async () => {
    await answer({ status: 401, body: { data: { error: "no" } } });
    await testButton(page).click();
    await page.getByRole("alert").getByText("smtp2go refused the API key").first().waitFor();
    await page.getByTestId("mail-last-test").getByText("Failed").waitFor();
    await shot(page, "api-test-failed", width);
  });
  await step(at("an answer of 200 that says nothing was sent is a failure"), async () => {
    await answer({ status: 200, body: { data: { succeeded: 0, failed: 1, failures: ["sender domain not verified"] } } });
    await testButton(page).click();
    await page.getByRole("alert").getByText("Verified Senders").first().waitFor();
  });
  await step(at("changing to SMTP asks for a password and keeps the key"), async () => {
    await way(page, "SMTP (any provider)").check();
    await page.getByText("What was typed for the other way is kept").waitFor();
    expect(await testButton(page).isDisabled(), "a test can be sent before saving");
    await field(page, "Server").fill("smtp.mail.example");
    await field(page, "User name").fill("foxsync@example.org");
    expect(await password(page).evaluate((x) => x.required), "no password is asked for");
    await password(page).fill("made-up mail password");
    await save(page).click();
    await page.getByPlaceholder("Saved, type a new one to change it").waitFor();
    expect((await apiKey(page).count()) === 0, "the API key field is still there");
    await page.getByText("Not tested").waitFor();
    await shot(page, "smtp-after-api", width);
  });
  await step(at("back to the API: the saved key is used, and the password is kept"), async () => {
    await answer(null);
    await way(page, "smtp2go API").check();
    expect(!(await apiKey(page).evaluate((x) => x.required)), "the saved key is asked for again");
    await save(page).click();
    await page.getByText("Not tested").waitFor();
    await testButton(page).click();
    await page.getByText("Test mail sent").waitFor();
    expect((await seen()).at(-1).key === KEY, "another key was sent");
    await way(page, "SMTP (any provider)").check();
    expect((await field(page, "Server").inputValue()) === "smtp.mail.example", "the SMTP server is gone");
    expect(!(await password(page).evaluate((x) => x.required)), "the saved password is asked for again");
    await way(page, "smtp2go API").check();
  });
  await step(at("a stopped and a held queue, in smtp2go's words, here and on the invitations page"), async () => {
    sql("UPDATE mail_settings SET queue_error = 'login:401'");
    sql("INSERT INTO invites (email, created_at, created_by, expires_at, mail_state, list_state) VALUES ('bob@example.org', 1, 'admin@example.org', 9999999999999, 'queued', 'off')");
    await page.reload();
    await page.getByTestId("mail-stopped").getByText("smtp2go refused the API key").waitFor();
    await shot(page, "api-stopped", width);
    await page.goto(api.server + "/app/#/admin/invites");
    await page.getByText("Smtp2go refused the API key (401)", { exact: false }).waitFor();
    sql("UPDATE mail_settings SET queue_error = NULL, hold_until = 9999999999999, holds = 1, hold_error = 'limit:429'");
    await page.goto(api.server + "/app/#/admin/mail");
    await page.reload();
    await page.getByTestId("mail-held").getByText("A limit at smtp2go is reached").waitFor();
    await page.getByText("Limit reached").waitFor();
    await shot(page, "api-limit", width);
  });
  await step(at("removing removes both ways"), async () => {
    const button = page.getByRole("button", { name: "Hold to remove the mail settings" });
    await button.hover();
    await page.mouse.down();
    await page.waitForTimeout(3300);
    await page.mouse.up();
    await page.getByText("Not set up").waitFor();
    await way(page, "smtp2go API").check();
    expect(await apiKey(page).evaluate((x) => x.required), "the key is still there");
    await way(page, "SMTP (any provider)").check();
    expect((await field(page, "Server").inputValue()) === "", "the server is still there");
  });
  await page.context().close();
}
await done();
