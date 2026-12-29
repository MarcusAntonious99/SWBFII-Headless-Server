Star Wars Battlefront II (2005): play on a friend's server over Tailscale

You need this only if you are NOT on the same home network as the server.
It contains no game files, and works with your own copy of the game.

1. Install Tailscale from https://tailscale.com/download and sign in. Accept
   the invitation that the server's owner sent you.
2. Find the folder that holds BattlefrontII.exe. It is called GameData.
     Steam: right-click the game > Manage > Browse local files
     GOG:   in Galaxy, the game's settings > Manage installation > Show folder
3. Copy dinput8.dll and swbf2-server.txt into that folder. If there already is
   a dinput8.dll, another mod put it there, and the two can't be used together.
4. Open swbf2-server.txt with Notepad, and write the server's address on the
   last line, such as 100.101.102.103. Your Tailscale shows it next to the
   name of the server's machine. Save the file.
5. Start Tailscale, then the game. Go to Multiplayer and choose LAN. The server
   is in the list.

The server isn't in the list?
- Check that Tailscale is connected, and that its list shows the server's
  machine as online.
- Look at swbf2-addon.log in the same folder. Its first line has the address
  the add-on uses. If there is no such file, the add-on isn't in the right
  folder.
- If Windows asks whether the game may use the network, allow it.

To remove the add-on, delete dinput8.dll, swbf2-server.txt and
swbf2-addon.log. Nothing else on your PC was changed.

This is free software under the GPL-3.0 (see LICENSE.txt). Source code:
https://github.com/MarcusAntonious99/SWBFII-Headless-Server/tree/main/plugin/addon
