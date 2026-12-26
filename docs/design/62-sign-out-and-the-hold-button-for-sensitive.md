## 62. Sign out, and the hold button for sensitive actions

The web app has a "Sign out" button: under the signed-in email in the sidebar, in the top bar on narrow screens, and on
the sign-up page (a person who signed in with the wrong address needs it there). It opens `/cdn-cgi/access/logout`, which
Cloudflare Access answers itself: it ends the person's session for every application behind the same Access organisation,
not only foxsync. Computers are not affected; they have their own login. The local app has no sign-in and no button.

`HoldButton` (`ui/src/ui.tsx`) is the button for sensitive actions from here on: outlined red, held for 3 seconds
(`HOLD_MS`) while solid red fills it from the left. Letting go, leaving the button or losing focus cancels. It works with
mouse, touch, and Space or Enter held down; a click from assistive technology, which cannot hold, asks for a second click.
Existing confirm dialogs stay until they are reworked.

