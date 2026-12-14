// The file manager on screen: menus and dialogs, tabs, places, the path
// bar, the folder and the status bar. Everything here only draws; the
// actions themselves live in actions.js.

// Dialogs and menus

function closeLayer() {
  document.querySelectorAll(".fm-menu, .fm-dialog-back").forEach((n) => n.remove());
}

// menu shows a list of actions at a point of the screen.
function menu(x, y, items) {
  closeLayer();
  const node = h(
    "div",
    { class: "fm-menu" },
    ...items
      .filter(Boolean)
      .map((item) =>
        item === "-"
          ? h("hr", {})
          : h(
              "button",
              {
                class: "fm-menu-item" + (item.danger ? " danger" : ""),
                disabled: !!item.disabled,
                onclick: () => {
                  closeLayer();
                  item.action();
                },
              },
              h("span", { class: "fm-menu-icon", icon: item.icon || "blank" }),
              item.label,
            ),
      ),
  );
  document.body.append(node);
  const box = node.getBoundingClientRect();
  node.style.left = Math.max(8, Math.min(x, window.innerWidth - box.width - 8)) + "px";
  node.style.top = Math.max(8, Math.min(y, window.innerHeight - box.height - 8)) + "px";
}
document.addEventListener("pointerdown", (e) => !e.target.closest(".fm-menu") && document.querySelectorAll(".fm-menu").forEach((n) => n.remove()), true);

// ask shows a small form and resolves to its values, or to null when
// dismissed. content, if given, is shown above the fields.
function ask({ title, text, fields, ok, danger, content }) {
  return new Promise((resolve) => {
    closeLayer();
    const done = (value) => {
      back.remove();
      resolve(value);
    };
    const inputs = (fields || []).map((f) =>
      f.options
        ? h("select", { name: f.key }, ...f.options.map((o) => h("option", { value: o.value }, o.label)))
        : h("input", { name: f.key, value: f.value || "", placeholder: f.label || "", spellcheck: "false", autocomplete: "off" }),
    );
    const form = h(
      "form",
      {
        class: "fm-dialog",
        onsubmit: (e) => {
          e.preventDefault();
          done(Object.fromEntries(inputs.map((i) => [i.name, i.value.trim()])));
        },
      },
      h("h2", {}, title),
      text ? h("p", { class: "muted" }, text) : null,
      content || null,
      ...inputs,
      h("div", { class: "row between" }, ok ? h("button", { type: "button", class: "button", onclick: () => done(null) }, t("cancel")) : h("span", {}), h("button", { class: "button primary" + (danger ? " danger" : "") }, ok || t("close"))),
    );
    const back = h("div", { class: "fm-dialog-back", onpointerdown: (e) => e.target === back && done(null) }, form);
    back.addEventListener("keydown", (e) => {
      if (e.key === "Escape") done(null);
      e.stopPropagation();
    });
    document.body.append(back);
    const first = inputs.find((i) => i.tagName === "INPUT") || form.querySelector("button.primary");
    first.focus();
    if (first.select) first.select();
  });
}

// Tabs and panels

function addTab(dev, path, background) {
  const tab = newTab();
  fm.tabs.push(tab);
  if (!background) {
    fm.panes[fm.side] = fm.tabs.length - 1;
    fm.tab = tab;
  }
  layout();
  fmGo(dev, path, false, tab);
  return tab;
}

function showTab(i) {
  const other = 1 - fm.side;
  if (fm.panes[other] === i) fm.panes[other] = fm.panes[fm.side];
  fm.panes[fm.side] = i;
  fm.tab = fm.tabs[i];
  layout();
}

function closeTab(i) {
  if (fm.tabs.length === 1) return;
  fm.tabs.splice(i, 1);
  const free = () => fm.tabs.findIndex((_, n) => !fm.panes.includes(n));
  fm.panes = fm.panes.map((p) => (p === null ? null : p === i ? -1 : p > i ? p - 1 : p));
  for (const side of [0, 1]) {
    if (fm.panes[side] !== -1) continue;
    const next = free();
    fm.panes[side] = next >= 0 ? next : side === 0 && fm.panes[1] !== null ? fm.panes[1] : null;
    if (side === 0 && fm.panes[0] === fm.panes[1]) fm.panes[1] = null;
  }
  if (fm.panes[0] === null) fm.panes = [0, null];
  if (fm.panes[fm.side] === null) fm.side = 0;
  fm.tab = fm.tabs[fm.panes[fm.side]];
  layout();
}

function toggleSplit() {
  if (fm.panes[1] !== null) {
    fm.panes[1] = null;
    fm.side = 0;
    fm.tab = fm.tabs[fm.panes[0]];
    return layout();
  }
  const spare = fm.tabs.findIndex((_, n) => n !== fm.panes[0]);
  if (spare >= 0) {
    fm.panes[1] = spare;
    return layout();
  }
  const from = fm.tab;
  const tab = newTab();
  fm.tabs.push(tab);
  fm.panes[1] = fm.tabs.length - 1;
  layout();
  fmGo(from.dev, from.res.path, false, tab);
}

function activate(side) {
  if (fm.side === side || fm.panes[side] === null) return;
  fm.side = side;
  fm.tab = fm.tabs[fm.panes[side]];
  view.id = fm.dev;
  view.path = fm.res ? fm.res.path : "";
  for (const tab of shown()) if (tab.root) tab.root.classList.toggle("active", tab === fm.tab);
  drawPlaces();
  drawTabs();
}

// Drawing

function drawTabs() {
  const strip = $("fm-tabs");
  if (!strip) return;
  strip.hidden = fm.tabs.length < 2;
  strip.replaceChildren(
    ...fm.tabs.map((tab, i) => {
      const d = (tab.dev && fmDevice(tab.dev)) || { type: "desktop", name: "" };
      const label = tab.res ? (tab.res.path ? baseOf(tab.res.path) : d.name) : "…";
      const node = h(
        "button",
        {
          class: "fm-tab" + (tab === fm.tab ? " active" : fm.panes.includes(i) ? " shown" : ""),
          title: tab.res ? d.name + " · " + tab.res.path : "",
          onclick: () => showTab(i),
          onauxclick: (e) => e.button === 1 && closeTab(i),
        },
        h("span", { class: "fm-tab-icon", icon: d.self ? "home" : d.type }),
        h("span", { class: "fm-tab-text" }, label),
        h("span", {
          class: "fm-tab-close",
          icon: "close",
          onclick: (e) => {
            e.stopPropagation();
            closeTab(i);
          },
        }),
      );
      return node;
    }),
    iconButton("plus", t("newTab"), () => addTab(fm.dev, fm.res ? fm.res.path : "")),
  );
}

function allShares() {
  return [...fm.ownShares.map((s) => ({ ...s, dev: SELF, owner: "" })), ...state.devices.filter((d) => d.connected).flatMap((d) => (d.shares || []).map((s) => ({ ...s, dev: d.id, owner: d.name })))];
}

function drawBar() {
  const bar = q(".fm-bar");
  const res = fm.res;
  if (!bar || !res) return;
  const tab = fm.tab;
  const d = fmDevice(fm.dev) || { name: "" };
  let crumbs;
  if (fm.pathEdit) {
    crumbs = h("input", {
      class: "fm-path",
      value: res.path,
      spellcheck: "false",
      onkeydown: (e) => {
        e.stopPropagation();
        if (e.key !== "Enter" && e.key !== "Escape") return;
        tab.pathEdit = false;
        if (e.key === "Enter" && e.target.value.trim()) fmGo(tab.dev, e.target.value.trim(), true, tab);
        inTab(tab, drawBar);
      },
      onblur: () => {
        if (!tab.pathEdit) return;
        tab.pathEdit = false;
        inTab(tab, drawBar);
      },
    });
    setTimeout(() => {
      crumbs.focus();
      crumbs.select();
    }, 0);
  } else {
    crumbs = h("div", {
      class: "fm-crumbs",
      title: t("editPath"),
      onclick: (e) => {
        if (e.target !== crumbs) return;
        tab.pathEdit = true;
        inTab(tab, drawBar);
      },
    });
    const crumb = (label, target, extra, iconName) => {
      const node = h("button", { class: "fm-crumb" + (extra || ""), onclick: () => fmGo(tab.dev, target, true, tab) }, iconName ? h("span", { class: "fm-crumb-icon", icon: iconName }) : null, label);
      dropOn(node, () => (target ? { dev: tab.dev, dir: target } : null));
      return node;
    };
    crumbs.append(crumb(d.name, "", " of-device", d.self ? "home" : d.type));
    if (res.path) {
      const sep = sepOf(res.path);
      let at = res.path.startsWith(sep) ? sep : "";
      const parts = res.path.split(sep).filter(Boolean);
      // Inside a network folder the path starts at the folder, not at the
      // disk; inside the home folder it starts at home, which the device
      // stands for.
      const inside = (p) => res.path === p.path || res.path.startsWith(p.path + sep);
      const share = allShares().find((s) => s.dev === fm.dev && inside(s));
      const home = fm.places.find((p) => p.kind === "home" && inside(p));
      const skip = share ? share.path.split(sep).filter(Boolean).length - 1 : home ? home.path.split(sep).filter(Boolean).length : 0;
      parts.forEach((part, i) => {
        at = at && !at.endsWith(sep) ? at + sep + part : at + part;
        if (i < skip) return;
        crumbs.append(h("span", { class: "fm-crumb-sep" }, "›"), crumb(part, at, i === parts.length - 1 ? " last" : ""));
      });
    }
  }
  const filter = h("input", {
    class: "fm-filter",
    placeholder: t("filter"),
    title: t("filterHint"),
    value: fm.filter,
    spellcheck: "false",
    oninput: (e) => {
      tab.filter = e.target.value;
      inTab(tab, drawContent);
    },
    onkeydown: (e) => {
      e.stopPropagation();
      if (e.key === "Enter" && e.target.value.trim()) inTab(tab, () => search(e.target.value.trim()));
      if (e.key === "Escape") e.target.blur();
    },
  });
  const flip = () => {
    fm.mode = fm.mode === "list" ? "grid" : "list";
    saveUI();
    for (const x of shown()) inTab(x, drawPane);
  };
  bar.replaceChildren(
    iconButton("back", t("back"), () => fmStep(tab.back, tab.forward), tab.back.length ? "" : " off"),
    iconButton("forward", t("forward"), () => fmStep(tab.forward, tab.back), (tab.forward.length ? "" : " off") + " fm-wide"),
    iconButton("up", t("up"), () => res.parent && fmGo(tab.dev, res.parent, true, tab), res.parent ? "" : " off"),
    crumbs,
    filter,
    iconButton("search", t("searchTitle"), searchPrompt, " fm-narrow"),
    iconButton(fm.mode === "list" ? "grid" : "list", t(fm.mode === "list" ? "viewIcons" : "viewList"), flip),
    h("button", { class: "icon-button", title: t("sort"), icon: "sort", onclick: viewMenu }),
    iconButton("folderPlus", t("newFolder"), newFolder, res.path ? "" : " off"),
    iconButton("upload", t("upload"), upload, res.path ? "" : " off"),
    iconButton("split", t("split"), toggleSplit, " fm-wide" + (fm.panes[1] !== null ? " on" : "")),
  );
  if (!fm.pathEdit) crumbs.scrollLeft = crumbs.scrollWidth;
}

function placeButton(iconName, label, active, action, onmenu, dest) {
  const node = h("button", { class: "fm-place" + (active ? " active" : ""), onclick: action, oncontextmenu: onmenu || ((e) => e.preventDefault()) }, h("span", { class: "fm-place-icon", icon: iconName }), h("span", { class: "fm-place-text" }, label));
  if (dest) dropOn(node, () => dest);
  return node;
}

function drawPlaces() {
  if (!$("fm-places") || !fm.res) return;
  const here = fm.res.path;
  const out = [];
  if (fm.places.length) {
    out.push(h("div", { class: "fm-places-head" }, t("places")));
    for (const p of fm.places) out.push(placeButton(placeIcons[p.kind] || "folder", p.kind === "home" ? t("homeFolder") : p.name, here === p.path, () => fmGo(fm.dev, p.path), null, { dev: fm.dev, dir: p.path }));
  }

  const forget = (list, item, e) => {
    e.preventDefault();
    menu(e.clientX, e.clientY, [
      {
        label: t("forgetPlace"),
        icon: "close",
        action: () => {
          fm[list] = fm[list].filter((x) => x !== item);
          saveUI();
          drawPlaces();
        },
      },
    ]);
  };
  const suffix = (dev) => (dev === fm.dev ? "" : " · " + ((fmDevice(dev) || {}).name || "?"));
  if (fm.bookmarks.length) {
    out.push(h("div", { class: "fm-places-head" }, t("bookmarks")));
    for (const b of fm.bookmarks) out.push(placeButton("star", b.name + suffix(b.dev), fm.dev === b.dev && here === b.path, () => fmGo(b.dev, b.path), (e) => forget("bookmarks", b, e), { dev: b.dev, dir: b.path }));
  }

  out.push(h("div", { class: "fm-places-head" }, t("shares"), iconButton("plus", t("newShare"), newShare)));
  const shares = allShares();
  if (!shares.length) out.push(h("p", { class: "fm-places-empty" }, t("noShares")));
  for (const s of shares) {
    out.push(
      placeButton(
        "share",
        s.owner ? s.name + " · " + s.owner : s.name,
        fm.dev === s.dev && here === s.path,
        () => fmGo(s.dev, s.path),
        (e) => {
          e.preventDefault();
          menu(e.clientX, e.clientY, [
            { label: t("open"), icon: "folder", action: () => fmGo(s.dev, s.path) },
            {
              label: t("shareRemove"),
              icon: "close",
              danger: true,
              action: async () => {
                if (!(await ask({ title: t("shareRemove"), text: t("shareRemoveText", s.name), ok: t("shareRemoveOk") }))) return;
                try {
                  await api.FS(s.dev, { op: "share.remove", path: s.path });
                } catch (err) {
                  toast(String(err), true);
                }
                loadOwnShares();
                refresh();
              },
            },
          ]);
        },
        { dev: s.dev, dir: s.path },
      ),
    );
  }

  out.push(h("div", { class: "fm-places-head" }, t("devices")));
  out.push(placeButton(state.self.deviceType === "phone" ? "phone" : "desktop", t("thisDeviceShort", state.self.deviceName), fm.dev === SELF, () => fmGo(SELF, ""), null, { dev: SELF, dir: "" }));
  for (const d of state.devices) if (d.connected && d.canBrowse) out.push(placeButton(d.type, d.name, fm.dev === d.id, () => fmGo(d.id, ""), null, { dev: d.id, dir: "" }));

  if (fm.recents.length) {
    out.push(h("div", { class: "fm-places-head" }, t("recents")));
    for (const r of fm.recents) out.push(placeButton(typeIcons[kindOf(r)] || "doc", r.name, false, () => reveal(r.dev, r.path), (e) => forget("recents", r, e)));
  }
  $("fm-places").replaceChildren(...out);
}

function nameNode(e) {
  const tab = fm.tab;
  if (fm.renaming !== e.path) {
    // What a search found says where it is.
    const where = fm.res.search ? parentOf(e.path).slice(fm.res.base.path.length).replace(/^[\\/]/, "") : "";
    return h("span", { class: "fm-name" }, e.name, where ? h("span", { class: "fm-where" }, where) : null);
  }
  const input = h("input", {
    class: "fm-rename",
    value: e.name,
    spellcheck: "false",
    draggable: "false",
    onclick: (ev) => ev.stopPropagation(),
    ondblclick: (ev) => ev.stopPropagation(),
    onkeydown: (ev) => {
      ev.stopPropagation();
      if (ev.key !== "Enter" && ev.key !== "Escape") return;
      const name = ev.target.value.trim();
      tab.renaming = null;
      if (ev.key === "Enter" && name && name !== e.name) act(() => api.FS(tab.dev, { op: "rename", path: e.path, to: name }));
      else inTab(tab, drawContent);
    },
    onblur: () => {
      if (tab.renaming === e.path) {
        tab.renaming = null;
        inTab(tab, drawContent);
      }
    },
  });
  setTimeout(() => {
    input.focus();
    const dot = e.dir ? -1 : e.name.lastIndexOf(".");
    input.setSelectionRange(0, dot > 0 ? dot : e.name.length);
  }, 0);
  return input;
}

function entryNode(e) {
  const tab = fm.tab;
  const kind = kindOf(e);
  let picture = h("span", { class: "fm-icon k-" + kind, icon: typeIcons[kind] });
  if (fm.mode === "grid" && thumbable.includes(extOf(e.name))) {
    const img = h("img", { class: "fm-thumb", loading: "lazy", alt: "", draggable: "false", src: fileURL("thumb", fm.dev, e.path, "&size=192&m=" + e.modified) });
    const fallback = picture;
    img.addEventListener("error", () => img.replaceWith(fallback));
    picture = img;
  }
  const date = e.modified ? new Date(e.modified * 1000).toLocaleDateString(language, { day: "2-digit", month: "short", year: "numeric" }) : "";
  const node = h(
    "div",
    {
      class: (fm.mode === "grid" ? "fm-tile" : "fm-row") + (fm.selected.has(e.path) ? " sel" : ""),
      "data-path": e.path,
      title: e.name,
      draggable: coarse.matches || fm.renaming === e.path ? "false" : "true",
      onclick: (ev) => {
        ev.stopPropagation();
        if (coarse.matches && !tab.selecting) return openEntry(e);
        select(e, ev);
      },
      ondblclick: (ev) => {
        ev.stopPropagation();
        if (!coarse.matches) openEntry(e);
      },
      oncontextmenu: (ev) => {
        ev.preventDefault();
        ev.stopPropagation();
        if (coarse.matches) {
          // A long press starts picking files; the actions wait in the bar below.
          tab.selecting = true;
          if (!tab.selected.has(e.path)) tab.selected.add(e.path);
          tab.anchor = e.path;
          return syncSelection();
        }
        if (!tab.selected.has(e.path)) select(e);
        entryMenu(e, ev.clientX, ev.clientY);
      },
      ondragstart: (ev) => {
        if (!tab.selected.has(e.path)) inTab(tab, () => select(e));
        drag = { dev: tab.dev, paths: [...tab.selected] };
        ev.dataTransfer.effectAllowed = "copyMove";
        ev.dataTransfer.setData("text/plain", drag.paths.join("\n"));
      },
    },
    h("span", { class: "fm-mark", icon: "check" }),
    picture,
    nameNode(e),
  );
  if (fm.mode === "list") node.append(h("span", { class: "fm-meta" }, e.dir ? "" : formatSize(e.size)), h("span", { class: "fm-meta date" }, date));
  if (e.dir) dropOn(node, () => ({ dev: tab.dev, dir: e.path }));
  return node;
}

function drawContent() {
  const content = q(".fm-content");
  if (!content || !fm.res) return;
  const tab = fm.tab;
  const entries = fmEntries();
  content.className = "fm-content " + fm.mode;
  const head = (key, label, extra) =>
    h(
      "button",
      {
        class: "fm-col" + (extra || "") + (fm.sort.key === key ? " on" : ""),
        onclick: (ev) => {
          ev.stopPropagation();
          fm.sort = { key, dir: fm.sort.key === key ? -fm.sort.dir : 1 };
          saveUI();
          for (const x of shown()) inTab(x, drawContent);
        },
      },
      label,
      fm.sort.key === key ? (fm.sort.dir > 0 ? " ↑" : " ↓") : "",
    );
  const out = [];
  if (fm.res.search) {
    out.push(
      h(
        "div",
        { class: "fm-banner" },
        h("span", { class: "fm-banner-icon", icon: "search" }),
        h("span", { class: "fm-banner-text" }, t("searchResults", fm.res.search, entries.length) + (fm.res.truncated ? " " + t("searchMore") : "")),
        h("button", { class: "button small", onclick: () => fmReload(tab) }, t("searchClose")),
      ),
    );
  }
  if (fm.mode === "list") out.push(h("div", { class: "fm-head" }, h("span", {}), head("name", t("byName")), head("size", t("bySize"), " right"), head("modified", t("byDate"), " right date")));
  if (fm.res.denied) out.push(h("p", { class: "muted fm-empty" }, t("accessOff")));
  else if (!entries.length) out.push(h("p", { class: "muted fm-empty" }, t(fm.filter || fm.res.search ? "nothingFound" : "emptyFolder")));
  else out.push(h("div", { class: "fm-items" }, ...entries.map(entryNode)));
  if (fm.res.truncated && !fm.res.search) out.push(h("p", { class: "muted small fm-empty" }, t("truncated")));
  content.replaceChildren(...out);
  drawStatus();
}

function drawStatus() {
  const bar = q(".fm-status");
  if (!bar || !fm.res) return;
  const tab = fm.tab;
  const list = picked();
  const left = h("span", { class: "fm-status-text" });
  if (list.length) {
    const size = list.reduce((sum, e) => sum + (e.dir ? 0 : e.size), 0);
    left.textContent = t("selected", list.length) + (size ? " · " + formatSize(size) : "");
  } else {
    const entries = fmEntries();
    const folders = entries.filter((e) => e.dir).length;
    left.textContent = t("counts", folders, entries.length - folders);
  }
  const out = [left];

  const job = (state.transfers || []).find((tr) => tr.state === "active");
  if (job) {
    const fill = h("i", {});
    fill.style.width = (job.size ? Math.min(100, (job.done / job.size) * 100) : 100) + "%";
    out.push(h("span", { class: "fm-job" + (job.size ? "" : " busy") }, h("span", { class: "fm-job-name" }, job.name), h("span", { class: "fm-job-bar" }, fill)));
  }

  const actions = h("span", { class: "fm-actions" });
  const run = (fn) => () => inTab(tab, fn);
  if (list.length) {
    const other = inTab(tab, otherTab);
    if (other && tab === fm.tab && other.res && other.res.path) actions.append(iconButton("forward", t("copyToOther"), run(() => toOther(list, false)), " fm-wide"));
    if (fm.dev !== SELF) actions.append(iconButton("download", t("download"), run(() => download(list))));
    actions.append(iconButton("copy", t("copy"), run(() => toClip(list, false))), iconButton("cut", t("cut"), run(() => toClip(list, true))));
    if (list.length === 1) actions.append(iconButton("rename", t("rename"), run(() => rename(list[0]))));
    actions.append(
      iconButton("trash", t("delete"), run(() => removeEntries(list)), " danger"),
      iconButton("close", t("deselect"), run(() => {
        tab.selected.clear();
        syncSelection();
      })),
    );
  } else if (fm.clip && fm.res.path && !fm.res.search) {
    actions.append(
      h("button", { class: "button primary small", onclick: run(() => paste()) }, h("span", { class: "button-icon", icon: "paste" }), t(fm.clip.cut ? "moveHere" : "pasteHere", fm.clip.paths.length)),
      iconButton("close", t("cancel"), () => {
        fm.clip = null;
        for (const x of shown()) inTab(x, drawStatus);
      }),
    );
  }
  out.push(actions);
  bar.replaceChildren(...out);
}

function drawPane() {
  if (!fm.root || !fm.res) return;
  fm.root.classList.toggle("selecting", fm.selecting);
  drawBar();
  drawContent();
}

// layout builds the panels for the tabs on screen.
function layout() {
  const holder = $("fm-panes");
  if (!holder) return;
  if (narrow.matches && fm.panes[1] !== null) {
    fm.panes[1] = null;
    fm.side = 0;
  }
  fm.tab = fm.tabs[fm.panes[fm.side]];
  for (const tab of fm.tabs) tab.root = null;
  holder.classList.toggle("split", fm.panes[1] !== null);
  holder.replaceChildren(
    ...fm.panes.map((index, side) => {
      if (index === null) return null;
      const tab = fm.tabs[index];
      const content = h("div", {
        class: "fm-content",
        onclick: () => {
          if (content.dataset.banded) return;
          tab.selected.clear();
          inTab(tab, syncSelection);
        },
        oncontextmenu: (e) => {
          e.preventDefault();
          if (tab.res && tab.res.path && !tab.res.search) inTab(tab, () => folderMenu(e.clientX, e.clientY));
        },
        onpointerdown: (e) => inTab(tab, () => band(e, content)),
      });
      dropOn(content, () => (tab.res && tab.res.path && !tab.res.search ? { dev: tab.dev, dir: tab.res.path } : null));
      const root = h(
        "div",
        { class: "fm-pane" + (tab === fm.tab ? " active" : "") },
        h("div", { class: "fm-top" }, side === 0 ? iconButton("close", t("close"), () => show(narrow.matches ? { kind: "home" } : { kind: "device", id: fm.dev === SELF ? null : fm.dev }), " fm-leave") : null, h("div", { class: "fm-bar" })),
        content,
        h("div", { class: "fm-status" }),
      );
      // Whatever is touched in a panel makes it the one in use first.
      root.addEventListener("pointerdown", () => activate(side), true);
      root.addEventListener("focusin", () => activate(side));
      tab.root = root;
      return root;
    }).filter(Boolean),
  );
  for (const tab of shown()) inTab(tab, drawPane);
  drawTabs();
  drawPlaces();
}
