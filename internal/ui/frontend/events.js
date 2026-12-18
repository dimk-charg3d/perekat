// Server-sent events from the daemon. The stream is optional: the desktop
// window talks to the daemon over bindings rather than HTTP, and the /events
// endpoint may be absent in a build, so a missing stream is not an error.
// The periodic refresh in shell.js keeps the interface working either way.

const perekatEvents = (() => {
  const listeners = new Map();
  let source = null;
  let tries = 0;
  let stopped = false;
  let queued = false;
  let dirty = false;

  // endpoint is the web API's event stream; the token travels in the query
  // because EventSource cannot set headers.
  function endpoint() {
    if (!api.web) return "";
    return "/api/events?token=" + encodeURIComponent(location.hash.slice(1));
  }

  function emit(topic, payload) {
    for (const fn of listeners.get(topic) || []) {
      try {
        fn(payload);
      } catch (err) {
        // A listener must not stop the stream.
      }
    }
  }

  function onMessage(ev) {
    let msg;
    try {
      msg = JSON.parse(ev.data);
    } catch (err) {
      return;
    }
    const topic = msg.topic || msg.Topic || msg.type || "";
    const payload = msg.payload !== undefined ? msg.payload : msg.Payload !== undefined ? msg.Payload : msg;
    if (topic) emit(topic, payload);
    if (!topic || !/^(device|link|task|stream|settings|approval|compute)\./.test(topic)) return;
    // One refresh at a time for a burst of events, not one per event: an
    // event that arrives while a refresh is running marks it dirty, and the
    // same loop refreshes once more at the end.
    if (queued) {
      dirty = true;
      return;
    }
    queued = true;
    Promise.resolve().then(async () => {
      do {
        dirty = false;
        await refresh();
      } while (dirty);
      queued = false;
    });
  }

  function connect() {
    const url = endpoint();
    if (stopped || source || !url || typeof EventSource === "undefined") return;
    let es;
    try {
      es = new EventSource(url);
    } catch (err) {
      return;
    }
    source = es;
    es.onopen = () => {
      tries = 0;
    };
    es.onmessage = onMessage;
    es.onerror = () => {
      es.close();
      if (source === es) source = null;
      // An absent endpoint answers every try the same way: stop quietly
      // after a few rather than retrying forever in the background.
      if (++tries >= 3) {
        stopped = true;
        return;
      }
      setTimeout(connect, 1000 * 2 ** tries);
    };
  }

  return {
    // on subscribes to one topic; the returned function unsubscribes.
    on(topic, fn) {
      if (!listeners.has(topic)) listeners.set(topic, new Set());
      listeners.get(topic).add(fn);
      return () => listeners.get(topic).delete(fn);
    },
    start: connect,
  };
})();

// Start after every script: a message may arrive at once, and it calls into
// the shell and the pages.
window.addEventListener("load", () => perekatEvents.start());
