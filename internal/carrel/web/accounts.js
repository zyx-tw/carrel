// Steps of the sign-in, sign-up and invitation pages (accounts.go).
// A passkey step asks the site for options, lets the browser make or use a
// passkey, and sends the answer back. A password step posts the form.

const b64 = {
  encode(buf) {
    let s = "";
    for (const b of new Uint8Array(buf)) s += String.fromCharCode(b);
    return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  },
  decode(s) {
    s = s.replace(/-/g, "+").replace(/_/g, "/");
    const bin = atob(s + "=".repeat((4 - (s.length % 4)) % 4));
    return Uint8Array.from(bin, (c) => c.charCodeAt(0)).buffer;
  },
};

function creationOptions(o) {
  const k = o.publicKey;
  k.challenge = b64.decode(k.challenge);
  k.user.id = b64.decode(k.user.id);
  for (const c of k.excludeCredentials || []) c.id = b64.decode(c.id);
  return k;
}

function requestOptions(o) {
  const k = o.publicKey;
  k.challenge = b64.decode(k.challenge);
  for (const c of k.allowCredentials || []) c.id = b64.decode(c.id);
  return k;
}

function credentialJSON(c) {
  const r = c.response;
  const response = { clientDataJSON: b64.encode(r.clientDataJSON) };
  if (r.attestationObject) {
    response.attestationObject = b64.encode(r.attestationObject);
    if (r.getTransports) response.transports = r.getTransports();
  } else {
    response.authenticatorData = b64.encode(r.authenticatorData);
    response.signature = b64.encode(r.signature);
    if (r.userHandle) response.userHandle = b64.encode(r.userHandle);
  }
  return { id: c.id, rawId: b64.encode(c.rawId), type: c.type, response, clientExtensionResults: c.getClientExtensionResults() };
}

const { t } = await import(`/web/i18n.js${new URL(import.meta.url).search}`);
const status = document.querySelector("[role=status]");

async function post(path, body) {
  const r = await fetch(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
  const data = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(data.message || "Something went wrong. Reload the page and try again.");
  return data;
}

// run makes or uses a passkey at path. first holds what the options need;
// keep goes with both requests.
async function run(path, first, create, keep = {}) {
  const start = await post(path, { ...keep, ...first });
  const options = create ? creationOptions(start.options) : requestOptions(start.options);
  const credential = create ? await navigator.credentials.create({ publicKey: options }) : await navigator.credentials.get({ publicKey: options });
  return post(path, { ...keep, ceremony: start.ceremony, credential: credentialJSON(credential) });
}

function show(text) {
  status.textContent = t(text);
}

async function step(control, work) {
  control.disabled = true;
  show("");
  try {
    await work();
  } catch (e) {
    show(e.name === "NotAllowedError" ? "The passkey step was cancelled. Try again." : e.message);
  } finally {
    control.disabled = false;
  }
}

const signin = document.querySelector("[data-step=signin]");
if (signin) {
  signin.addEventListener("click", () =>
    step(signin, async () => {
      const done = await run("/accounts/signin", { query: location.search.slice(1) }, false);
      location.assign(done.redirect);
    }),
  );
}

const invite = document.querySelector("[data-step=invite]");
if (invite) {
  invite.addEventListener("click", () =>
    step(invite, async () => {
      // The token is in the fragment, so no request line or Referer holds it.
      const done = await run("/accounts/invite", {}, true, { token: decodeURIComponent(location.hash.slice(1)) });
      history.replaceState(null, "", location.pathname);
      invited(done);
    }),
  );
}

// invited hides both invitation steps and links to the sign-in page.
function invited(done) {
  for (const el of document.querySelectorAll("[data-step^=invite]")) el.hidden = true;
  show(done.message);
  const next = document.createElement("a");
  next.className = "btn default";
  next.href = done.next;
  next.textContent = t("Sign in");
  status.after(next);
}

const password = document.querySelector("[data-step=password]");
if (password) {
  password.addEventListener("submit", (e) => {
    e.preventDefault();
    step(password.querySelector("button"), async () => {
      const done = await post("/accounts/signin", { query: location.search.slice(1), username: password.username.value.trim(), password: password.password.value });
      location.assign(done.redirect);
    });
  });
}

const invitePassword = document.querySelector("[data-step=invite-password]");
if (invitePassword) {
  const token = decodeURIComponent(location.hash.slice(1));
  const name = invitePassword.username;
  // The page names the account, so the person knows their username.
  post("/accounts/invite", { token, who: true }).then(
    (who) => {
      name.value = who.username;
      name.placeholder = "";
    },
    (e) => {
      name.placeholder = "";
      show(e.message);
    },
  );
  invitePassword.addEventListener("submit", (e) => {
    e.preventDefault();
    step(invitePassword.querySelector("button"), async () => {
      const password = invitePassword.password.value;
      const done = await post("/accounts/invite", { token, password });
      history.replaceState(null, "", location.pathname);
      // Sign in with the new password through the usual sign-in.
      try {
        const start = await fetch(done.next);
        const signedIn = await post("/accounts/signin", { query: new URL(start.url).search.slice(1), username: done.username, password });
        location.assign(signedIn.redirect);
      } catch {
        invited(done);
      }
    });
  });
}
