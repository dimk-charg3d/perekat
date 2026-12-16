// The device sidebar and the pages of a device, the relay and settings.

// Sidebar

function renderSidebar() {
  $("devices-label").textContent = t("devices");
  $("refresh").innerHTML = icons.refresh;
  $("refresh").title = t("refresh");
  $("no-devices").textContent = t("noDevices");
  $("self").textContent = state ? t("thisDevice", state.self.deviceName) + (build ? " · " + build : "") : "";

  const relay = state && state.relay;
  $("nav-relay").replaceChildren(h("span", { class: "nav-icon", icon: "cloud" }), h("span", { class: "nav-text" }, t("remoteAccess")));
  if (relay && relay.configured) $("nav-relay").append(h("i", { class: "dot" + (relay.connected ? " on" : " bad") }));
  $("nav-relay").classList.toggle("active", view.kind === "relay");
  $("nav-clip").replaceChildren(h("span", { class: "nav-icon", icon: "paste" }), h("span", { class: "nav-text" }, t("clipTitle")));
  $("nav-clip").classList.toggle("active", view.kind === "clipboard");
  $("nav-files").replaceChildren(h("span", { class: "nav-icon", icon: "folder" }), h("span", { class: "nav-text" }, t("actBrowse")));
  $("nav-files").classList.toggle("active", view.kind === "files");
  $("nav-settings").replaceChildren(h("span", { class: "nav-icon", icon: "settings" }), h("span", { class: "nav-text" }, t("settings")));
  $("nav-settings").classList.toggle("active", view.kind === "settings");
  $("nav-agents").replaceChildren(h("span", { class: "nav-icon", icon: "agent" }), h("span", { class: "nav-text" }, t("agents")));
  $("nav-agents").classList.toggle("active", view.kind === "agents");

  const devices = state ? state.devices : [];
  $("no-devices").hidden = devices.length > 0;
  $("device-list").replaceChildren(
    ...devices.map((d) =>
      h(
        "button",
        { class: "device" + ((view.kind === "device" || view.kind === "sync") && view.id === d.id ? " active" : ""), onclick: () => show({ kind: "device", id: d.id }) },
        tinted(h("span", { class: "device-icon" + (d.paired ? " paired" : ""), icon: d.type }), d.id),
        h("span", { class: "device-text" }, h("span", { class: "device-name" }, d.name, d.main ? h("span", { class: "main-mark", title: t("mainMark"), icon: "star" }) : null), h("span", { class: "device-status" }, h("i", { class: dotClass(d) }), shortStatus(d))),
      ),
    ),
  );
}

// Device view

function tile(iconName, title, sub, action, primary) {
  return h(
    "button",
    { class: "tile" + (primary ? " primary" : ""), onclick: action },
    h("span", { class: "tile-icon", icon: iconName }),
    h("span", { class: "tile-title" }, title),
    h("span", { class: "tile-sub" }, sub),
  );
}

function notice(title, text, ...actions) {
  return h("div", { class: "notice" }, h("h2", {}, title), h("p", { class: "muted" }, text), actions.length ? h("div", { class: "row" }, ...actions) : null);
}

function codeNotice(title, d, ...actions) {
  return h("div", { class: "notice" }, h("h2", {}, title), h("div", { class: "code" }, formatKey(d.key)), h("p", { class: "muted" }, t("codeText")), h("div", { class: "row" }, ...actions));
}

const button = (label, cls, action) => h("button", { class: "button " + cls, onclick: action }, label);

function transferRow(tr) {
  let status = (tr.incoming ? t("from") : t("to")) + " · " + formatSize(tr.size);
  if (tr.state === "failed") status = t("failed", tr.error);
  else if (tr.state === "done" && tr.path) status += " · " + tr.path;
  else if (tr.state === "active") status = Math.round(tr.size ? (100 * tr.done) / tr.size : 0) + "% · " + formatSize(tr.size);
  const fill = h("div", {});
  fill.style.width = (tr.size ? (100 * tr.done) / tr.size : 0) + "%";
  return h(
    "div",
    { class: "transfer " + tr.state },
    h("span", { class: "transfer-arrow" }, tr.incoming ? "↓" : "↑"),
    h("div", { class: "transfer-text" }, h("div", { class: "transfer-name" }, tr.name), h("div", { class: "transfer-status" }, status), tr.state === "active" ? h("div", { class: "bar" }, fill) : null),
  );
}

function renderDevice() {
  const d = state.devices.find((x) => x.id === view.id);
  if (!d) {
    return h("div", { class: "empty" }, h("h1", {}, t("pick")), h("p", { class: "muted" }, t("pickText")));
  }
  const head = h(
    "header",
    {},
    h("span", { class: "head-icon" + (d.paired ? " paired" : ""), icon: d.type }),
    h("div", { class: "head-text" }, h("h1", {}, d.name), h("p", { class: "muted" }, h("i", { class: dotClass(d) }), longStatus(d), linkBadge(d))),
    h("button", {
      class: "icon-button",
      title: t("color"),
      icon: "palette",
      onclick: () => {
        pickerOpen = !pickerOpen;
        render();
      },
    }),
    d.paired ? h("button", { class: "icon-button", title: t("forget"), icon: "trash", onclick: () => run(() => api.Unpair(d.id), t("forgotten")) }) : null,
  );

  const body = h("div", { class: "body" });
  if (pickerOpen) {
    body.append(
      h(
        "div",
        { class: "swatches" },
        ...palette.map((color) => {
          const swatch = h("button", {
            class: "swatch" + (colorOf(d.id) === color ? " active" : ""),
            onclick: () =>
              run(async () => {
                await api.SetDeviceColor(d.id, color);
                colors[d.id] = color;
                pickerOpen = false;
                render();
              }),
          });
          swatch.style.background = color;
          return swatch;
        }),
      ),
    );
  }
  if (d.pairing === "incoming") {
    body.append(codeNotice(t("incomingTitle"), d, button(t("accept"), "primary", () => run(() => api.Pair(d.id, d.key))), button(t("reject"), "", () => run(() => api.Unpair(d.id)))));
  } else if (d.pairing === "requested") {
    body.append(codeNotice(t("requestedTitle"), d, button(t("cancel"), "", () => run(() => api.Unpair(d.id)))));
  } else if (!d.paired) {
    body.append(notice(t("pairTitle"), t("pairText"), button(t("pair"), "primary", () => run(() => api.Pair(d.id), t("pairSent")))));
  } else if (!d.connected) {
    body.append(h("p", { class: "muted" }, t("offlineText")));
  } else {
    const tiles = h("div", { class: "tiles" });
    if (d.canRemote && !api.web) tiles.append(tile("remote", t("actRemote"), t("actRemoteSub"), () => run(() => api.Remote(d.id)), true));
    if (d.canRemote && api.web) tiles.append(tile("remote", t("actPad"), t("actPadSub"), () => show({ kind: "pad", id: d.id }), true));
    tiles.append(
      tile("file", t("actFile"), t("actFileSub"), () =>
        run(
          () => api.SendFiles(d.id, t("chooseFiles")),
          (count) => count > 0 && t("filesSent", count),
        ),
      ),
      tile("ping", t("actPing"), t("actPingSub"), () => run(() => api.Ping(d.id), t("pingSent"))),
    );
    tiles.append(tile("sync", t("actSync"), t("actSyncSub"), () => show({ kind: "sync", id: d.id })));
    if (d.canBrowse) tiles.append(tile("folder", t("actBrowse"), t("actBrowseSub"), () => show({ kind: "files", id: d.id, path: "" })));
    if (d.canLock) tiles.append(tile("lock", t("actLock"), t("actLockSub"), () => run(() => api.Lock(d.id), t("lockSent"))));
    if (d.canRing) tiles.append(tile("ring", t("actRing"), t("actRingSub"), () => run(() => api.Ring(d.id), t("ringSent"))));
    body.append(tiles);

    const commands = d.commands || [];
    body.append(
      h("h3", {}, t("commands")),
      commands.length
        ? h("div", { class: "chips" }, ...commands.map((c) => h("button", { class: "chip", title: c.command, onclick: () => run(() => api.Run(d.id, c.key), t("commandSent", c.name)) }, c.name)))
        : h("p", { class: "muted small" }, t("noCommands")),
    );
  }

  const notes = (state.notes || []).filter((n) => n.deviceId === d.id).slice(0, 12);
  if (notes.length) {
    body.append(
      h("h3", {}, t("notes")),
      h(
        "div",
        { class: "notes" },
        ...notes.map((n) =>
          h(
            "div",
            { class: "note" },
            h("div", { class: "note-text" }, h("div", { class: "note-title" }, (n.app && n.app !== n.title ? n.app + " · " : "") + n.title), h("div", { class: "note-body" }, n.text)),
            h("span", { class: "note-time" }, new Date(n.time).toLocaleTimeString(language, { hour: "2-digit", minute: "2-digit" })),
            n.canReply
              ? h(
                  "button",
                  {
                    class: "button small",
                    onclick: async () => {
                      const out = await ask({ title: n.title, text: n.text, fields: [{ key: "text", label: t("replyText") }], ok: t("replySend") });
                      if (out && out.text) run(() => api.Reply(d.id, n.key, out.text), t("replySent"));
                    },
                  },
                  t("reply"),
                )
              : null,
          ),
        ),
      ),
    );
  }

  const transfers = (state.transfers || []).filter((tr) => tr.deviceId === d.id);
  if (transfers.length) body.append(h("h3", {}, t("files")), h("div", { class: "transfers" }, ...transfers.map(transferRow)));
  return tinted(h("div", { class: "page" }, head, body), d.id);
}

// Remote access view. Its forms are built once, so typing is not disturbed
// by the periodic refresh; only the status part follows the state.

const field = (id, placeholder, extra) => h("input", { id, placeholder, autocomplete: "off", spellcheck: "false", ...(extra || {}) });

function renderRelay() {
  const setup = h(
    "form",
    {
      class: "card",
      onsubmit: async (e) => {
        e.preventDefault();
        const b = $("setup-button");
        b.disabled = true;
        b.textContent = t("settingUp");
        await run(() => api.RelaySetup($("relay-address").value, $("relay-user").value, $("relay-password").value), t("joined"));
        if ($("setup-button")) {
          $("relay-password").value = "";
          b.disabled = false;
          b.textContent = t("setup");
        }
      },
    },
    h("h2", {}, t("setupTitle")),
    h("p", { class: "muted small" }, t("setupText")),
    field("relay-address", t("address"), { required: true }),
    h("div", { class: "row" }, field("relay-user", t("login"), { value: "root" }), field("relay-password", t("password"), { type: "password" })),
    h("button", { class: "button primary", id: "setup-button" }, t("setup")),
  );
  const join = h(
    "form",
    {
      class: "card",
      onsubmit: (e) => {
        e.preventDefault();
        run(() => api.RelayJoin($("relay-code").value.trim()), t("joined"));
      },
    },
    h("h2", {}, t("joinTitle")),
    h("p", { class: "muted small" }, t("joinText")),
    h("div", { class: "row" }, field("relay-code", t("code"), { required: true }), h("button", { class: "button" }, t("join"))),
  );
  return h(
    "div",
    { class: "page" },
    h("header", {}, h("span", { class: "head-icon", icon: "cloud" }), h("div", { class: "head-text" }, h("h1", {}, t("remoteAccess")), h("p", { class: "muted" }, t("relayIntro")))),
    h("div", { class: "body" }, h("div", { id: "relay-status" }), h("div", { id: "relay-forms" }, setup, join)),
  );
}

function updateRelay() {
  if (!$("relay-status")) return;
  const relay = state.relay;
  $("relay-forms").hidden = relay.configured;
  if (!relay.configured) {
    $("relay-status").replaceChildren();
    return;
  }
  $("relay-status").replaceChildren(
    h(
      "div",
      { class: "card" },
      h("h2", {}, t("relayServer", relay.host)),
      h("p", { class: relay.connected ? "good" : "bad" }, h("i", { class: "dot" + (relay.connected ? " on" : " bad") }), relay.connected ? t("relayOn") : t("relayDown")),
      h("p", { class: "muted small" }, t("relayAdd")),
      h("div", { class: "code-line" }, relay.code),
      h("div", { id: "relay-qr", class: "qr-box" }),
      h("div", { class: "row" }, button(t("copyCode"), "primary", () => run(() => api.Copy(relay.code), t("copied"))), button(t("leave"), "", () => run(() => api.RelayLeave(), t("left")))),
    ),
  );
  // The code as a picture, for a phone's camera: drawn once per code.
  if (relayQR.code !== relay.code) {
    relayQR.code = relay.code;
    relayQR.node = h("div", { class: "qr-wrap" });
    qrImage(relay.code)
      .then((img) => relayQR.node.append(img, h("p", { class: "muted small" }, t("relayQR"))))
      .catch(() => {});
  }
  $("relay-qr").append(relayQR.node);
}
const relayQR = { code: "", node: null };

// Settings view, also built once per visit.

function commandRow(name, command) {
  const row = h(
    "div",
    { class: "row command-row" },
    h("input", { class: "cmd-name", placeholder: t("cmdName"), value: name, spellcheck: "false" }),
    h("input", { class: "cmd-line", placeholder: t("cmdLine"), value: command, spellcheck: "false" }),
    h("button", { class: "icon-button", type: "button", title: t("remove"), icon: "trash", onclick: () => {
        // Removing a command that was saved takes effect at once, without Save.
        const form = row.closest("form");
        row.remove();
        if (name && form) form.requestSubmit();
      },
    }),
  );
  return row;
}

async function renderSettings() {
  const [settings, commands] = await Promise.all([api.Settings(), api.Commands()]);

  const langButton = (code, label) =>
    h(
      "button",
      {
        type: "button",
        class: "segment" + (settings.language === code ? " active" : ""),
        onclick: () =>
          run(async () => {
            settings.language = code;
            await api.SaveSettings(settings);
            language = code;
            document.documentElement.lang = code;
            show(view);
          }),
      },
      label,
    );

  const general = h(
    "form",
    {
      class: "card",
      onsubmit: (e) => {
        e.preventDefault();
        run(async () => {
          settings.name = $("set-name").value;
          settings.downloadDir = $("set-folder").value;
          settings.clipboard = $("set-clipboard").checked;
          settings.kdeConnect = $("set-kde").checked;
          settings.fileAccess = $("set-files").checked;
          if ($("set-autostart")) settings.autostart = $("set-autostart").checked;
          settings.main = $("set-main").value;
          settings.transport = $("set-transport").value;
          settings.mirror = $("set-mirror").checked;
          await api.SaveSettings(settings);
        }, t("saved"));
      },
    },
    h("h2", {}, t("general")),
    h("label", {}, t("name"), h("input", { id: "set-name", value: settings.name, spellcheck: "false", required: true }), h("span", { class: "muted small" }, t("nameHint"))),
    h(
      "label",
      {},
      t("folder"),
      h(
        "div",
        { class: "row" },
        h("input", { id: "set-folder", value: settings.downloadDir, spellcheck: "false", required: true }),
        !api.web &&
          h(
          "button",
          {
            type: "button",
            class: "button",
            onclick: () =>
              run(async () => {
                const dir = await api.ChooseFolder($("set-folder").value, t("folder"));
                if (dir) $("set-folder").value = dir;
              }),
          },
          t("choose"),
        ),
      ),
    ),
    h(
      "label",
      { class: "switch-line" },
      h("span", {}, t("clipboard"), h("span", { class: "muted small block" }, t("clipboardHint"))),
      h("input", { id: "set-clipboard", type: "checkbox", class: "switch", checked: settings.clipboard }),
    ),
    h(
      "label",
      { class: "switch-line" },
      h("span", {}, t("kde"), h("span", { class: "muted small block" }, t("kdeHint"))),
      h("input", { id: "set-kde", type: "checkbox", class: "switch", checked: settings.kdeConnect }),
    ),
    h(
      "label",
      { class: "switch-line" },
      h("span", {}, t("fileAccess"), h("span", { class: "muted small block" }, t("fileAccessHint"))),
      h("input", { id: "set-files", type: "checkbox", class: "switch", checked: settings.fileAccess }),
    ),
    h(
      "label",
      {},
      t("mainDevice"),
      h(
        "select",
        { id: "set-main" },
        h("option", { value: "", selected: !settings.main }, t("mainNone")),
        h("option", { value: "self", selected: settings.main === "self" }, t("thisDeviceShort", settings.name)),
        ...state.devices.filter((d) => d.paired).map((d) => h("option", { value: d.id, selected: settings.main === d.id }, d.name)),
      ),
      h("span", { class: "muted small" }, t("mainHint")),
    ),
    h(
      "label",
      {},
      t("transport"),
      h("select", { id: "set-transport" }, h("option", { value: "direct", selected: settings.transport !== "relay" }, t("transportDirect")), h("option", { value: "relay", selected: settings.transport === "relay" }, t("transportRelay"))),
      h("span", { class: "muted small" }, t("transportHint")),
    ),
    h(
      "label",
      { class: "switch-line" },
      h("span", {}, t("mirror"), h("span", { class: "muted small block" }, t("mirrorHint"))),
      h("input", { id: "set-mirror", type: "checkbox", class: "switch", checked: settings.mirror }),
    ),
    settings.canAutostart
      ? h(
          "label",
          { class: "switch-line" },
          h("span", {}, t("autostart"), h("span", { class: "muted small block" }, t("autostartHint"))),
          h("input", { id: "set-autostart", type: "checkbox", class: "switch", checked: settings.autostart }),
        )
      : null,
    h("div", { class: "row between" }, h("div", { class: "segments" }, langButton("ru", "Русский"), langButton("en", "English")), h("button", { class: "button primary" }, t("save"))),
  );

  const phoneCard =
    window.Android && window.Android.notificationAccess
      ? h(
          "div",
          { class: "card" },
          h("h2", {}, t("notifyTitle")),
          h("p", { class: "muted small" }, t("notifyHint")),
          h("div", { class: "row" }, h("button", { type: "button", class: "button", onclick: () => window.Android.notificationAccess() }, t("notifyOpen"))),
        )
      : null;

  const lockCard =
    window.Android && window.Android.lockAccess
      ? h(
          "div",
          { class: "card" },
          h("h2", {}, t("lockTitle")),
          h("p", { class: "muted small" }, t("lockHint")),
          h("div", { class: "row" }, h("button", { type: "button", class: "button", onclick: () => window.Android.lockAccess() }, t("lockOpen"))),
        )
      : null;

  const rows = h("div", { id: "command-rows" }, ...Object.entries(commands).sort().map(([name, command]) => commandRow(name, command)));
  const commandsCard = h(
    "form",
    {
      class: "card",
      onsubmit: (e) => {
        e.preventDefault();
        run(async () => {
          const out = {};
          for (const row of rows.children) {
            const name = row.querySelector(".cmd-name").value.trim();
            const line = row.querySelector(".cmd-line").value.trim();
            if (name || line) out[name] = line;
          }
          await api.SaveCommands(out);
        }, t("saved"));
      },
    },
    h("h2", {}, t("myCommands")),
    h("p", { class: "muted small" }, t("myCommandsHint")),
    rows,
    h("div", { class: "row between" }, h("button", { type: "button", class: "button", onclick: () => rows.append(commandRow("", "")) }, t("addCommand")), h("button", { class: "button primary" }, t("save"))),
  );

  const quit = h("div", { class: "card row between" }, h("p", { class: "muted small" }, t("quitHint")), button(t("quit"), "", () => api.Quit()));

  return h(
    "div",
    { class: "page" },
    h("header", {}, h("span", { class: "head-icon", icon: "settings" }), h("div", { class: "head-text" }, h("h1", {}, t("settings")))),
    h("div", { class: "body" }, general, phoneCard, lockCard, commandsCard, quit),
  );
}
