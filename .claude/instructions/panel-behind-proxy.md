# Put the admin panel behind a reverse proxy

How to serve the panel at `https://<name>` on the default ports, with the proxy (Traefik, Caddy, nginx) holding the certificate and redirecting http to https. What the mode checks and why: `.claude/docs/admin-panel.md` ("Behind a reverse proxy").

1. Start the hub with the address the proxy connects to and the address it connects from:

   ```sh
   envmgr parent serve --addr <lan-ip>:7777 --web --web-addr <lan-ip>:80 --web-behind-proxy <proxy-ip>
   ```

   Use `127.0.0.1:80` and `--web-behind-proxy 127.0.0.1` when the proxy runs on the same machine. Name only the proxy's own address: a machine inside a trusted range can claim to be any visitor.

2. Port 80 needs a permission on Linux when the hub does not run as root. In its systemd unit:

   ```ini
   [Service]
   AmbientCapabilities=CAP_NET_BIND_SERVICE
   CapabilityBoundingSet=CAP_NET_BIND_SERVICE
   ```

   A user unit (`systemctl --user`, what `envmgr parent service install` makes) cannot get it: use a port above 1023 there. Only the proxy sees that port.

3. Route the name to `http://<lan-ip>:80` in the proxy. It must redirect http to https, pass `Host` on unchanged, and set `X-Forwarded-Proto` and `X-Forwarded-For` itself (Traefik does all but the redirect by default). Traefik:

   ```yaml
   http:
     routers:
       envmgr:
         rule: Host(`envmgr.example.com`)
         entryPoints: [websecure]
         service: envmgr
         tls: {}
     services:
       envmgr:
         loadBalancer:
           servers:
             - url: http://<lan-ip>:80
   ```

4. Leave port 7777 out of the proxy. Children pin the hub's own certificate, so a proxy that ends TLS breaks `envmgr join`. If the panel's name now points at the proxy, give the hub a second name for children and make new invites with it.

5. Check: `https://<name>` shows the panel without a certificate warning; `http://<lan-ip>/` from another machine answers 403 `this address answers only the reverse proxy`. With a webhook on `admin.login_failed`, a wrong login reports your own address, not the proxy's.

Between the proxy and the hub, passwords and codes travel unencrypted. Keep both on the same machine or on a network you trust, and firewall the port to the proxy as well.

| Answer | Cause |
| --- | --- |
| 403 `this address answers only the reverse proxy` | The request came from another address than `--web-behind-proxy`: opened directly, or the proxy uses another of its addresses. |
| 403 `the panel is only served over https` | The proxy got the visitor over http (no redirect), or does not send `X-Forwarded-Proto`. |
| 400 `the proxy must send the visitor's address` | No usable `X-Forwarded-For`. |
| 403 on `/setup` only | The proxy changes `Host`. |
