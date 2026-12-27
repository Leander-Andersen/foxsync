// The Mail page of the admin section at 360 and 1280 px, sending by SMTP. Driven by agent/scripts/e2e-mail.sh.
import { done, expect, field, need, open, save, shot, sql, step, testButton } from "./maillib.mjs";

const PART = need("ML_PART");
const PASSWORD = "made-up mail password";

if (PART === "nokey") {
  await step("without SETTINGS_KEY: the steps to set it (the command for a terminal among them), and the form is off", async () => {
    const page = await open(1280);
    const box = page.getByTestId("mail-no-key");
    await box.getByRole("button", { name: "Make a key" }).waitFor();
    await box.getByText("With a terminal instead").click();
    await box.getByText("npx wrangler secret put SETTINGS_KEY").waitFor();
    expect(await field(page, "Server").isDisabled(), "the server field can be typed in");
    expect(await save(page).isDisabled(), "Save can be pressed");
    await shot(page, "no-secret");
  });
} else {
  const page = await open(1280);
  await step("empty: nothing to test yet", async () => {
    await page.getByText("Not set up").waitFor();
    expect(await testButton(page).isDisabled(), "a test can be sent without settings");
    await shot(page, "empty");
  });
  await step("a name the server refuses says what to type", async () => {
    await field(page, "Server").fill("192.168.1.10");
    await field(page, "User name").fill("foxsync@example.org");
    await page.locator('input[type="password"]').fill(PASSWORD);
    await field(page, "Sender address").fill("foxsync@example.org");
    await save(page).click();
    await page.getByRole("alert").getByText("Type the server's name").waitFor();
    expect((await field(page, "Server").getAttribute("aria-invalid")) === "true", "the field is not marked");
  });
  await step("saved: the password is not shown again, only that it is saved", async () => {
    await field(page, "Server").fill("smtp.mail.example");
    await page.getByLabel("587,").check();
    await save(page).click();
    await page.getByPlaceholder("Saved, type a new one to change it").waitFor();
    expect((await page.locator('input[type="password"]').inputValue()) === "", "the password field is not empty");
    expect(!(await page.content()).includes(PASSWORD), "the password is in the page");
    await page.getByText("Not tested").waitFor();
    await shot(page, "saved");
  });
  await step("another server asks for the password again, and a test waits for the save", async () => {
    await field(page, "Server").fill("other.mail.example");
    await page.getByText("Type the password again: a saved one").waitFor();
    expect(await page.locator('input[type="password"]').evaluate((x) => x.required), "the password is not required");
    expect(await testButton(page).isDisabled(), "a test can be sent with unsaved changes");
    await field(page, "Server").fill("smtp.mail.example");
    await page.getByPlaceholder("Saved, type a new one to change it").waitFor();
  });
  await step("a failed test mail says what to do, and is remembered", async () => {
    await testButton(page).click();
    await page.getByRole("alert").getByText("The test mail was not sent").waitFor();
    await page.getByTestId("mail-last-test").getByText("Failed").waitFor();
    await page.getByText("Last test failed").first().waitFor();
    await shot(page, "test-failed");
  });
  await step("a stopped queue says why and offers to start again", async () => {
    sql("UPDATE mail_settings SET queue_error = 'login:535'");
    sql(
      "INSERT INTO invites (email, created_at, created_by, expires_at, mail_state, list_state) VALUES ('bob@example.org', 1, 'admin@example.org', 9999999999999, 'queued', 'off'), ('carol@example.org', 2, 'admin@example.org', 9999999999999, 'queued', 'off')",
    );
    await page.reload();
    const box = page.getByTestId("mail-stopped");
    await box.getByText("refused the user name or password").waitFor();
    await box.getByText("2 mails wait.").waitFor();
    await shot(page, "queue-stopped");
    await box.getByRole("button", { name: "Test and start again" }).click();
    await page.getByRole("alert").getByText("The test mail was not sent").waitFor();
    await box.waitFor();
  });
  await step("saving starts it again", async () => {
    await save(page).click();
    await page.getByTestId("mail-stopped").waitFor({ state: "detached" });
  });
  await step("a held queue says why and when it tries again", async () => {
    sql("UPDATE mail_settings SET hold_until = 9999999999999, holds = 1, hold_error = 'refused', queue_error = NULL");
    await page.reload();
    const box = page.getByTestId("mail-held");
    await box.getByText("No connection to the server").waitFor();
    await box.getByText("No mail is lost").waitFor();
    await shot(page, "queue-held");
  });
  await step("removing needs the button held", async () => {
    const button = page.getByRole("button", { name: "Hold to remove the mail settings" });
    await button.click();
    await button.waitFor();
    await button.hover();
    await page.mouse.down();
    await page.waitForTimeout(3300);
    await page.mouse.up();
    await page.getByText("Not set up").waitFor();
    expect((await field(page, "Server").inputValue()) === "", "the server is still typed in");
  });
}
await done();
