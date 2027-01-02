# Before you test foxsync on Windows

This is a test version. It can have faults that lose or mix up browser data.

**Make a backup of your browser profile first.** Close the browser and copy its profile folder somewhere else
(Firefox: `%APPDATA%\Mozilla\Firefox\Profiles`, Waterfox: `%APPDATA%\Waterfox\Profiles`, Chrome:
`%LOCALAPPDATA%\Google\Chrome\User Data`, Edge and Brave have their own folder beside it).

## What it does

- Copies the parts of your browser profiles that you choose (bookmarks, history, settings, add-ons) to the server you
  connect it to, encrypted on your computer before it leaves, and brings them to your other computers.
- Works with Firefox, Waterfox, Chrome, Edge, Brave, Vivaldi, Opera and Opera GX.
- Never copies saved passwords, cookies, sign-ins, form history or payment data.
- In Chrome and the browsers built on it, extensions and themes are only listed on Windows: you install them yourself
  from the links in the list.
- A browser that is open is not written to. What comes from your other computers waits until you close it, and its
  history is sent after you close it. Some browsers keep running after the last window is closed; quit them there.
- Runs for your account only, without administrator rights. While it syncs, a fox icon is by the clock. "Quit
  foxsync" there closes it.
- It asks before it starts when you sign in. You can change that in its Settings, or in Windows under Settings, Apps,
  Startup.

## What it stores

- On your computer, in `%LOCALAPPDATA%\foxsync`: the program, its settings, your encryption key, logs, and backups
  of what it changed in your profiles.
- On the server: your profiles, encrypted, and what the server's administrator sees: the computer's name, the
  account, times and sizes.
- Automatic error reports are sent only if you say yes.

## Installing

The installer and the program are not code-signed. Windows may show "Windows protected your PC" or name the publisher
as unknown. Whether to run it is your decision. Only get the installer from the server of the person who asked you to
test.

Some computers with Windows 11 have Smart App Control on. It blocks programs that are not signed and gives no way past it.
Then this version cannot be tested there. Leave Smart App Control as it is, and tell the person who asked you to test.

**If Windows Security (Defender) or another antivirus program warns about foxsync: stop.** Do not go on. Send the exact
words of the warning, the name it gives the threat and what you were doing to the person who asked you to test.

## When something goes wrong

Press **Report a problem** (bottom of the menu, in Settings, beside an error message, or on the tray icon), say what happened and when, and press Send; quote the number you get. You can look at everything before it goes; the server's administrator can read it.

## Removing it

Windows Settings, Apps, Installed apps, foxsync, Uninstall. Your settings and keys stay in the folder above for
another install; delete the folder to be rid of them.
