#!/bin/sh

# Start fail2ban with the 3x-ipl jail
if [ "$XUI_ENABLE_FAIL2BAN" = "true" ]; then
    LOG_FOLDER="${XUI_LOG_FOLDER:-/var/log/x-ui}"
    mkdir -p "$LOG_FOLDER"
    touch "$LOG_FOLDER/3xipl.log" "$LOG_FOLDER/3xipl-banned.log"

    mkdir -p /etc/fail2ban/jail.d /etc/fail2ban/filter.d /etc/fail2ban/action.d

    cat > /etc/fail2ban/jail.d/3x-ipl.conf << EOF
[3x-ipl]
enabled=true
backend=auto
filter=3x-ipl
action=3x-ipl
logpath=$LOG_FOLDER/3xipl.log
maxretry=1
findtime=32
bantime=30m
EOF

    cat > /etc/fail2ban/filter.d/3x-ipl.conf << 'EOF'
[Definition]
datepattern = ^%%Y/%%m/%%d %%H:%%M:%%S
failregex   = \[LIMIT_IP\]\s*Email\s*=\s*<F-USER>.+</F-USER>\s*\|\|\s*Disconnecting OLD IP\s*=\s*<ADDR>\s*\|\|\s*Timestamp\s*=\s*\d+
ignoreregex =
EOF

    # Ports to exempt from the ban so an over-limit proxy client can never lock
    # the administrator out of SSH or the panel. The ban still covers every other
    # TCP port (including all Xray inbounds), so IP-limit keeps working for inbounds
    # added later without regenerating these files.
    SSH_PORTS=$(grep -oE '^[[:space:]]*Port[[:space:]]+[0-9]+' /etc/ssh/sshd_config 2>/dev/null | grep -oE '[0-9]+' | paste -sd, -)
    [ -z "$SSH_PORTS" ] && SSH_PORTS="22"
    PANEL_PORT=$(/app/x-ui setting -show true 2>/dev/null | grep -Eo 'port: .+' | awk '{print $2}')
    # Panel backend is behind Nginx in OMID public HTTPS mode.
    [ -n "${XUI_PORT:-}" ] && PANEL_PORT="$XUI_PORT"
    EXEMPT_PORTS="$SSH_PORTS"
    [ -n "$PANEL_PORT" ] && EXEMPT_PORTS="$EXEMPT_PORTS,$PANEL_PORT"
    EXEMPT_PORTS="$EXEMPT_PORTS,2053" # Nginx public port

    cat > /etc/fail2ban/action.d/3x-ipl.conf << EOF
[INCLUDES]
before = iptables-allports.conf

[Definition]
actionstart = <iptables> -N f2b-<name>
              <iptables> -A f2b-<name> -j <returntype>
              <iptables> -I <chain> -j f2b-<name>

actionstop = <iptables> -D <chain> -j f2b-<name>
             <actionflush>
             <iptables> -X f2b-<name>

actioncheck = <iptables> -n -L <chain> | grep -q 'f2b-<name>[ \t]'

actionban = <iptables> -I f2b-<name> 1 -s <ip> -p tcp -m multiport ! --dports <exemptports> -j <blocktype>
            <iptables> -I f2b-<name> 1 -s <ip> -p udp -m multiport ! --dports <exemptports> -j <blocktype>
            echo "\$(date +"%%Y/%%m/%%d %%H:%%M:%%S")   BAN   [Email] = <F-USER> [IP] = <ip> banned for <bantime> seconds." >> $LOG_FOLDER/3xipl-banned.log

actionunban = <iptables> -D f2b-<name> -s <ip> -p tcp -m multiport ! --dports <exemptports> -j <blocktype>
              <iptables> -D f2b-<name> -s <ip> -p udp -m multiport ! --dports <exemptports> -j <blocktype>
              echo "\$(date +"%%Y/%%m/%%d %%H:%%M:%%S")   UNBAN   [Email] = <F-USER> [IP] = <ip> unbanned." >> $LOG_FOLDER/3xipl-banned.log

[Init]
name = default
chain = INPUT
exemptports = $EXEMPT_PORTS
EOF

    fail2ban-client -x start
fi

# Certificate auto-renewal: acme.sh (installed by the panel's SSL menu) relies
# on a root crontab entry, but the crontab is lost when the container is
# recreated and crond was never started. Re-register the job and run crond so
# renewals actually fire; mount /root/.acme.sh as a volume to keep acme state.
if [ -f /root/.acme.sh/acme.sh ]; then
    /root/.acme.sh/acme.sh --install-cronjob >/dev/null 2>&1
    crond
fi

# Fresh databases must be seeded with the /parham/ base path: the settings
# guard below can only rewrite an EXISTING database, so on a first boot
# (or a host that wipes the container filesystem on restart) the seed
# default is the only thing that decides the path.
export XUI_INIT_WEB_BASE_PATH="${XUI_INIT_WEB_BASE_PATH:-/parham/}"

# Parham hidden-panel mode is ON by default: the domain root serves
# the bat game (404) and the panel is only reachable under /parham.
# Set PARHAM_HIDE_PANEL=0 only to explicitly disable it.
if [ "$PARHAM_HIDE_PANEL" != "0" ]; then
    cp /app/nginx-hidden.conf /etc/nginx/http.d/default.conf
fi

# Never let the webDomain/subDomain settings lock the panel: when either is
# non-empty, the panel and sub servers reject every request whose Host does
# not match exactly, and behind a platform edge that rewrites Host that means
# a total lockout after the next restart. All addressing lives in the host
# groups, so keep both settings empty at every container start.
# In hidden mode nginx only exposes the panel under /parham, so the panel's
# own Web Base Path must be /parham/ too — a DB carried over from a
# root-hosted setup keeps '/' and the panel then 404s its own UI.
if [ -f /etc/x-ui/x-ui.db ]; then
    PARHAM_FIX_BASEPATH=0
    [ "$PARHAM_HIDE_PANEL" != "0" ] && PARHAM_FIX_BASEPATH=1
    PARHAM_FIX_BASEPATH="$PARHAM_FIX_BASEPATH" python3 - <<'PYEOF' || true
import os, sqlite3
try:
    db = sqlite3.connect("/etc/x-ui/x-ui.db")
    db.execute("UPDATE settings SET value='' WHERE key IN ('webDomain','subDomain') AND value<>''")
    if os.environ.get("PARHAM_FIX_BASEPATH") == "1":
        db.execute("UPDATE settings SET value='/parham/' WHERE key='webBasePath' AND value<>'/parham/'")
    # A host/template can ship a foreign x-ui.db in /etc/x-ui (seen on a
    # test VPS, 2026-12-25): the panel then boots on someone else's user
    # and the documented admin/admin first login is rejected. When the
    # database holds no inbounds and no clients it is not a panel in
    # use, so reset its login to the classic admin/admin first login.
    # A database with real inbounds/clients is never touched.
    def count(table):
        try:
            return db.execute("SELECT COUNT(*) FROM " + table).fetchone()[0]
        except Exception:
            return -1
    if count("inbounds") == 0 and count("clients") == 0 and count("users") > 0:
        # bcrypt hash of "admin" (same value EnsureFirstUser seeds).
        admin_hash = "$2a$10$T7HZBlUBz8fUsNga0vDYwuJ7cxO37/VIMHNqarUacoBkskNz3wOpS"
        db.execute("UPDATE users SET username='admin', password=? WHERE id=(SELECT MIN(id) FROM users)", (admin_hash,))
        db.execute("DELETE FROM users WHERE id<>(SELECT MIN(id) FROM users)")
        print("[parham] empty foreign database detected, login reset to admin/admin")
    db.commit()
    db.close()
    print("[parham] settings guards applied (domains cleared, base path /parham/ in hidden mode)")
except Exception as e:
    print("[parham] settings guard skipped:", e)
PYEOF
fi

# Port-free HTTPS addressing: when an ACME certificate exists in
# /etc/x-ui/certs (issued from the panel's Let's Encrypt card), nginx takes
# over public port 443 and splits it by SNI: TLS clients (browser panel
# under /parham/, subscription under /sub/) go to the internal HTTPS site
# on 8443, while plain non-TLS traffic (the VLESS TCP inbound, moved to
# PARHAM_TCP443_BACKEND, default 10444) is passed through untouched.
# Client configs keep using port 443. Without a certificate nothing here
# is generated and 443 stays free for an inbound, as before.
mkdir -p /etc/nginx/stream.d
rm -f /etc/nginx/stream.d/parham443.conf /etc/nginx/http.d/https443.conf
PARHAM_CERT=""
for crt in /etc/x-ui/certs/*.crt; do
    [ -f "$crt" ] || continue
    key="${crt%.crt}.key"
    if [ -f "$key" ]; then
        PARHAM_CERT="$crt"
        PARHAM_KEY="$key"
        break
    fi
done
# Inbounds restored from a backup may reference a certificate by an older
# domain name; alias the issued cert to any missing panel.* name.
if [ -n "$PARHAM_CERT" ]; then
    for alias in panel.parham3xuipanel.dpdns.org; do
        [ -f "/etc/x-ui/certs/$alias.crt" ] || cp "$PARHAM_CERT" "/etc/x-ui/certs/$alias.crt" 2>/dev/null || true
        [ -f "/etc/x-ui/certs/$alias.key" ] || cp "$PARHAM_KEY" "/etc/x-ui/certs/$alias.key" 2>/dev/null || true
    done
fi
if [ -n "$PARHAM_CERT" ]; then
    TCP443_BACKEND="${PARHAM_TCP443_BACKEND:-10444}"
    cat > /etc/nginx/stream.d/parham443.conf <<EOF
map \$ssl_preread_server_name \$parham443_backend {
    ""      127.0.0.1:$TCP443_BACKEND;
    default 127.0.0.1:8443;
}
server {
    listen 443;
    ssl_preread on;
    proxy_pass \$parham443_backend;
    proxy_connect_timeout 10s;
    proxy_timeout 1h;
}
EOF
    cat > /etc/nginx/http.d/https443.conf <<EOF
server {
    listen 8443 ssl;
    server_name _;
    ssl_certificate $PARHAM_CERT;
    ssl_certificate_key $PARHAM_KEY;
    client_max_body_size 64m;
    access_log /dev/stdout;
    error_log /dev/stderr notice;

    location = /healthz {
        access_log off;
        default_type text/plain;
        return 200 "ok\n";
    }

    location ~ ^/ws(?:/|\$) {
        proxy_pass http://127.0.0.1:8081;
        proxy_http_version 1.1;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
        proxy_buffering off;
    }

    location ~* ^/(?:sub|json|clash|mihomo|clash-legacy|loc)/ {
        proxy_pass https://127.0.0.1:2096;
        proxy_ssl_verify off;
        proxy_http_version 1.1;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 60s;
    }

    include /etc/nginx/http.d/subpaths/*.conf;

    location /parham {
        proxy_pass https://127.0.0.1:8080;
        proxy_ssl_verify off;
        proxy_http_version 1.1;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 300s;
    }

    location / {
        return 404;
    }
    error_page 404 /__parham_game;
    location = /__parham_game {
        internal;
        root /app/hidden;
        rewrite ^ /game.html break;
        add_header Cache-Control "no-store" always;
    }
}
EOF
    # The panel and sub servers now speak HTTPS themselves, so the plain
    # 2053 site must proxy to them over HTTPS too (it died on plain HTTP
    # upstreams after the certificate was issued).
    sed -i 's|proxy_pass http://127.0.0.1:8080;|proxy_pass https://127.0.0.1:8080;\n        proxy_ssl_verify off;|' /etc/nginx/http.d/default.conf
    sed -i 's|proxy_pass http://127.0.0.1:2096;|proxy_pass https://127.0.0.1:2096;\n        proxy_ssl_verify off;|' /etc/nginx/http.d/default.conf
    echo "[parham] port-free HTTPS on 443 enabled (cert: $PARHAM_CERT, plain TCP backend: $TCP443_BACKEND)"
fi

# Custom subscription paths (e.g. /vip/ instead of /sub/): nginx only
# proxies the known sub paths, so a customized path fell into the 404
# game. Read the paths from the panel database and generate a location
# for each custom one. Regenerated on every container start, so after
# changing the path in panel settings, restart the container once.
mkdir -p /etc/nginx/http.d/subpaths
rm -f /etc/nginx/http.d/subpaths/custom.conf
if [ -f /etc/x-ui/x-ui.db ]; then
    PARHAM_SUB_SCHEME=http
    [ -n "$PARHAM_CERT" ] && PARHAM_SUB_SCHEME=https
    PARHAM_SUB_SCHEME="$PARHAM_SUB_SCHEME" python3 - <<'PYEOF' || true
import os, re, sqlite3
scheme = os.environ.get("PARHAM_SUB_SCHEME", "http")
known = {"/sub/", "/json/", "/clash/", "/mihomo/", "/clash-legacy/", "/loc/"}
try:
    db = sqlite3.connect("/etc/x-ui/x-ui.db")
    rows = dict(db.execute(
        "SELECT key, value FROM settings WHERE key IN ('subPath','subJsonPath','subClashPath')"
    ).fetchall())
    db.close()
except Exception as e:
    print("[parham] custom sub paths skipped:", e)
    rows = {}
blocks = []
for key in ("subPath", "subJsonPath", "subClashPath"):
    path = (rows.get(key) or "").strip()
    if not path or path in known:
        continue
    if not re.fullmatch(r"/[A-Za-z0-9][A-Za-z0-9/_-]*", path):
        print("[parham] ignoring unsafe sub path:", path)
        continue
    if not path.endswith("/"):
        path += "/"
    verify = "\n        proxy_ssl_verify off;" if scheme == "https" else ""
    blocks.append(f"""    location {path} {{
        proxy_pass {scheme}://127.0.0.1:2096;{verify}
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 60s;
    }}""")
if blocks:
    with open("/etc/nginx/http.d/subpaths/custom.conf", "w") as f:
        f.write("\n\n".join(blocks) + "\n")
    print("[parham] custom sub paths proxied:", ", ".join(
        (rows.get(k) or "") for k in ("subPath", "subJsonPath", "subClashPath")))
PYEOF
fi

# Run panel and Nginx under Supervisor for the OMID reverse-proxy image.
exec /usr/bin/supervisord -n -c /etc/supervisord.conf
