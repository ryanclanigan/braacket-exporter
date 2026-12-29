const panel = document.querySelector("#oor-admin");
const search = panel.querySelector("#oor-search");
const player = panel.querySelector("#oor-player");
const account = search.querySelector("select");
const localInput = search.querySelector("input");
const localStatus = search.querySelector("span");
const showAccounts = playerCombobox(localInput, account, localStatus);
const history = player.querySelector("#oor-history");
const preview = player.querySelector("form");
const confirmation = panel.querySelector("#oor-confirm");
const entrant = confirmation.querySelector("select");
const tagInput = confirmation.querySelector("input");
const tagStatus = confirmation.querySelector("span");
const showEntrants = playerCombobox(tagInput, entrant, tagStatus);
const sets = confirmation.querySelector("#oor-sets");
const save = confirmation.querySelector("button");
const status = panel.querySelector("[role=status]");
let eventData;

async function run(message, action) {
  const fields = panel.querySelector("fieldset");
  fields.disabled = true;
  status.textContent = message;
  try {
    status.textContent = await action() || "";
  } catch (err) {
    status.textContent = err.message;
  } finally {
    fields.disabled = false;
  }
}

async function request(path, method = "GET", payload) {
  const response = await leagueFetch(path, {
    method,
    headers: { "Content-Type": "application/json" },
    body: payload && JSON.stringify({ playerId: Number(account.value), ...payload }),
  });
  const data = await response.json();
  if (!response.ok) throw new Error(data.error || "Could not load attendance.");
  return data;
}

function renderHistory(events) {
  history.replaceChildren();
  for (const event of events) {
    const row = document.createElement("div");
    const link = document.createElement("a");
    link.href = event.url;
    link.target = "_blank";
    link.rel = "noopener";
    link.textContent = event.name;
    const remove = document.createElement("button");
    remove.className = "button-tertiary";
    remove.textContent = "Remove";
    remove.onclick = () => {
      if (!confirm(`Remove ${event.name} for ${account.selectedOptions[0].text}?`)) return;
      run("Removing…", async () => {
        renderHistory(await request("api/oor", "DELETE", { id: event.id }));
        return "Attendance removed.";
      });
    };
    row.append(event.date + " · ", link, " · " + event.tag + " ", remove);
    history.append(row);
  }
}

async function loadHistory() {
  confirmation.hidden = true;
  history.replaceChildren();
  renderHistory(await request("api/oor?playerId=" + account.value));
}

let searchTimer;
let searchVersion = 0;
localInput.oninput = () => {
  const version = ++searchVersion;
  clearTimeout(searchTimer);
  player.hidden = confirmation.hidden = true;
  account.replaceChildren(new Option("", ""));
  status.textContent = "";
  const tag = localInput.value.trim();
  localStatus.textContent = tag ? "Searching…" : "";
  showAccounts();
  if (!tag) return;
  searchTimer = setTimeout(async () => {
    try {
      const data = await request("api/players?" + new URLSearchParams({ search: tag, limit: 50 }));
      if (version !== searchVersion) return;
      for (const p of data.results) {
        const option = new Option(`${p.name} · #${p.canonicalPlayerId} · ${p.tournaments} events`, p.canonicalPlayerId);
        option.dataset.tag = p.name;
        account.add(option);
      }
      localStatus.textContent = data.results.length ? "" : "No local players found.";
    } catch (err) {
      if (version !== searchVersion) return;
      localStatus.textContent = err.message;
    }
    showAccounts();
  }, 200);
};
account.onchange = () => {
  player.hidden = false;
  run("Loading events…", loadHistory);
};

let entries = [];
function filterEntrants(query) {
  const matches = entries.filter(([,p]) => p.tag.toLowerCase().includes(query));
  entrant.replaceChildren(new Option("", ""),
    ...matches.map(([id,p]) => new Option(`${p.tag} · ${p.matches.length} sets`, id)));
  tagStatus.textContent = matches.length ? "" : "No matching bracket tags.";
  showEntrants();
}
tagInput.oninput = () => {
  filterEntrants(tagInput.value.trim().toLowerCase());
  entrant.onchange();
};
preview.oninput = () => { confirmation.hidden = true; };
preview.onsubmit = (e) => {
  e.preventDefault();
  run("Reading brackets…", async () => {
    confirmation.hidden = true;
    eventData = await request("api/oor", "POST", { url: preview.querySelector("input").value.trim() });
    confirmation.querySelector("strong").textContent = eventData.name + " · " + eventData.date;
    entries = Object.entries(eventData.entrants).sort((a,b) => a[1].tag.localeCompare(b[1].tag));
    tagInput.value = "";
    filterEntrants("");
    const matching = entries.filter(([,p]) => p.tag.toLowerCase() === account.selectedOptions[0].dataset.tag.toLowerCase());
    if (matching.length === 1) {
      entrant.value = matching[0][0];
      tagInput.value = entrant.selectedOptions[0].text;
    }
    entrant.onchange();
    confirmation.hidden = false;
  });
};
entrant.onchange = () => {
  const entry = eventData.entrants[entrant.value];
  save.disabled = !entry;
  sets.replaceChildren();
  if (!entry) {
    save.textContent = "Save attendance";
    return;
  }
  for (const m of entry.matches) {
    const line = document.createElement("div");
    line.textContent = `${m.won ? "W" : "L"} ${m.score} vs ${m.opponent} · ${m.round}`;
    sets.append(line);
  }
  save.textContent = "Save attendance for " + account.selectedOptions[0].dataset.tag;
};
save.onclick = () => run("Saving…", async () => {
  renderHistory(await request("api/oor", "POST", { token: eventData.token, entrant: entrant.value }));
  confirmation.hidden = true;
  preview.reset();
  return "Attendance saved. Public attendance updates on reload.";
});
