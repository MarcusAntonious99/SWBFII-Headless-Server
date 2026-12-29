# Playing over Tailscale

Friends outside your home network can play on your server over [Tailscale](https://tailscale.com). They need Tailscale and a small add-on for their game. Players at home need neither.

## You, the server's owner

1. Install Tailscale on the machine that runs the server, if it isn't there yet. On TrueNAS it is in the app catalog.
2. In the server's settings, leave **Who can join** on "local network and Tailscale".
3. In [Tailscale's admin console](https://login.tailscale.com/admin/machines), open the menu of that machine, choose **Share** and send your friend the invitation. They get access to this one machine, and to nothing else in your network.
4. **Limit what they can reach.** By default a friend can open everything on that machine, including its login page. In the console's **Access controls**, a rule whose source is `*` also counts for people you share with. Give your own devices and your friends a rule each instead, with the server's Tailscale address in place of `100.x.y.z`:

   ```json
   "grants": [
     {"src": ["autogroup:member"], "dst": ["*"], "ip": ["*"]},
     {"src": ["autogroup:shared"], "dst": ["100.x.y.z"], "ip": ["udp:3656", "udp:3658"]}
   ]
   ```

   If you already have rules of your own, change only those with `*` as source. Devices with a tag aren't members, and need a rule of their own.
5. Send your friend `swbf2-tailscale-addon.zip` from the [latest release](https://github.com/MarcusAntonious99/SWBFII-Headless-Server/releases/latest).

## Your friend

1. Install [Tailscale](https://tailscale.com/download), sign in and accept the invitation.
2. Unpack the add-on and follow its `README.txt`: two files go into the game's `GameData` folder, and the server's address goes into `swbf2-server.txt`. The right address is the one that their own Tailscale shows for the server.
3. Start the game, and choose the server under Multiplayer > LAN.

## If you have Tailscale on your PC at home

Nothing to do. The server also answers PCs that reach it through a Tailscale subnet route, which Windows uses even at home.

## If it doesn't work

- **The server isn't in the friend's list:** the first line of `swbf2-addon.log` in their game folder shows the address in use. Stop the game server and look at the server's log: "searches for servers from another network" means that their search arrived. If that is missing, check that Tailscale is connected and the rules above.
- **The game shows the server twice:** a PC at home has the add-on installed. Remove it there.
