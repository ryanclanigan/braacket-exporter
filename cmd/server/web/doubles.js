async function loadDoublesRankings(summary, getJSON, initialSystem) {
  const form = document.querySelector("#doubles-filters");
  const fields = form.elements;
  const query = new URLSearchParams(location.search);
  const buttons = document.querySelectorAll("[data-model]");
  const rows = document.querySelector("#doubles-rows");
  const explanation = document.querySelector("#doubles-explanation");
  const message = document.querySelector("#doubles-message");
  const table = document.querySelector("#doubles-table");
  const reset = form.querySelector(".doubles-reset");
  const today = new Intl.DateTimeFormat("sv-SE", { timeZone: "America/Denver" }).format(new Date());
  const start = new Date(today);
  start.setUTCFullYear(start.getUTCFullYear() - 2);
  fields.startDate.value = query.get("startDate") || start.toISOString().slice(0, 10);
  fields.endDate.value = query.get("endDate") || today;
  fields.minTournaments.value = query.get("minTournaments") || 3;
  fields.tournamentNameLike.value = query.get("tournamentNameLike") || "";
  function setMinimumDate() {
    fields.endDate.min = fields.startDate.value;
  }
  setMinimumDate();
  fields.startDate.addEventListener("input", setMinimumDate);
  let board, period;
  const pager = document.querySelector("#doubles-pages");
  const unique = document.querySelector("#unique-teams");
  const search = document.querySelector("#find-doubles");
  unique.checked = query.get("unique") === "1";
  const help = {
    skill: "Team skill averages both players’ doubles Colley ratings across all partners.",
    partnership: "Colley rates each pair as one competitor using only their sets together.",
    individual: "Modified Colley accounts for teammates and opponents across doubles sets. Singles results have no effect."
  };
  const trueSkillHelp = {
    skill: "Team skill combines both players’ doubles TrueSkill estimates and discounts uncertainty.",
    partnership: "TrueSkill rates each pair using only sets they played together.",
    individual: "TrueSkill estimates each player’s doubles skill across partners. Singles results have no effect."
  };
  function selectModel(model) {
    const individual = model === "individual";
    fields.model.value = model;
    unique.parentElement.hidden = individual;
    document.querySelector("#participant-label").textContent = individual ? "Player" : "Team";
    document.querySelector("#minimum-label").textContent = individual ? "Min. events per player" : "Min. events together";
    const resetParams = new URLSearchParams({league: activeLeague, format: "doubles", model, system: fields.system.value});
    if (unique.checked) resetParams.set("unique", "1");
    reset.search = resetParams;
    buttons.forEach(button => button.setAttribute("aria-pressed", String(button.dataset.model === model)));
    explanation.textContent = (fields.system.value === "trueskill" ? trueSkillHelp : help)[model] + (!individual && unique.checked
      ? " Starting at #1, teams with either player already listed are skipped." : "");
    if (!board) return;
    if (board.minActiveTeams) {
      explanation.textContent += " Standard doubles only · " + board.minActiveTeams + "+ teams with a completed non-DQ set.";
    }
    pager.hidden = true;
    rows.replaceChildren();
    if (individual && !board.individuals) {
      table.hidden = true;
      summary.textContent = "Individual ratings unavailable";
      message.textContent = "This snapshot predates individual ratings. ";
      const live = document.createElement("a");
      live.textContent = "View this period live";
      live.href = "ranking?" + new URLSearchParams(new FormData(form));
      message.append(live);
      return;
    }
    function ranked(key) {
      const list = individual ? board.individuals : board.teams;
      const sorted = [...list].sort((a, b) => {
        const diff = b[key] - a[key];
        if (Math.abs(diff) > 1e-12) return diff;
        return individual ? (a.id < b.id ? -1 : a.id > b.id ? 1 : 0)
          : JSON.stringify(a.ids).localeCompare(JSON.stringify(b.ids), "en");
      });
      if (individual || !unique.checked) return sorted;
      const seen = new Set();
      return sorted.filter(team => {
        if (team.ids.some(id => seen.has(id))) return false;
        team.ids.forEach(id => seen.add(id));
        return true;
      });
    }
    const ordered = ranked(individual ? "skill" : model);
    const term = search.value.toLowerCase().trim();
    const matches = ordered.map((entry, index) => ({
      entry, rank: index + 1, name: individual ? entry.name : entry.players.join(" / ")
    })).filter(item => item.name.toLowerCase().includes(term));
    const ranks = new Map();
    if (!individual) ordered.forEach((team, i) => ranks.set(pairKey(team.ids), i + 1));
    doublesPages(pager, matches, pageSize, (items, changed) => {
      rows.replaceChildren();
      for (const {entry, name, rank} of items) {
        const row = rows.insertRow();
        row.className = "doubles-entry";
        const percentage = (100 * entry.wins / (entry.wins + entry.losses)).toFixed(1) + "%";
        for (const value of [rank, name, entry[individual ? "skill" : model].toFixed(4),
          entry.wins + "–" + entry.losses, entry.events, percentage]) {
          row.insertCell().textContent = value;
        }
        row.cells[3].dataset.percentage = percentage;
        const ids = individual ? [entry.id] : entry.ids;
        if (!ids?.length || !ids.every(Boolean)) continue;
        const toggle = document.createElement("button");
        toggle.className = "player-toggle";
        toggle.type = "button";
        toggle.textContent = name;
        toggle.setAttribute("aria-expanded", "false");
        row.cells[1].replaceChildren(toggle);
        let detail;
        row.onclick = () => {
          if (!detail) {
            detail = document.createElement("tr");
            detail.className = "ranking-detail-row";
            detail.id = "doubles-detail-" + rank;
            toggle.setAttribute("aria-controls", detail.id);
            row.after(detail);
            const cell = detail.insertCell();
            cell.colSpan = 6;
            const params = new URLSearchParams({...period, playerId: ids[0]});
            if (!individual) params.set("partnerId", ids[1]);
            loadDoublesHistory(cell, getJSON, params, entry, ranks);
          } else {
            detail.hidden = !detail.hidden;
          }
          toggle.setAttribute("aria-expanded", String(!detail.hidden));
        };
      }
      if (changed) rows.querySelector(".player-toggle")?.focus();
    });
    const total = individual ? board.individuals.length : board.teams.length;
    const count = matches.length;
    const label = individual ? "players" : "teams";
    summary.textContent = (count === total ? count : count + " of " + total) + " " + label +
      " · " + board.events + " events · " + board.sets.toLocaleString() + " sets";
    table.hidden = !count;
    message.textContent = count ? "" : term ? "No matching " + label + "." +
      (unique.checked && !individual ? " Try turning off One team per player." : "")
      : "No " + label + " qualified. Try a longer date range or a lower minimum.";
  }
  function switchView(model) {
    const url = new URL(location.href);
    url.searchParams.set("model", model);
    if (unique.checked) url.searchParams.set("unique", "1");
    else url.searchParams.delete("unique");
    history.replaceState(null, "", url);
    selectModel(model);
  }
  buttons.forEach(button => button.addEventListener("click", () => switchView(button.dataset.model)));
  unique.addEventListener("change", () => switchView(fields.model.value));
  search.addEventListener("input", () => selectModel(fields.model.value));
  form.addEventListener("formdata", event => {
    if (unique.checked) event.formData.set("unique", "1");
  });
  selectModel(Object.hasOwn(help, query.get("model")) ? query.get("model") : "skill");
  const source = document.querySelector("#doubles-source");
  const custom = ["startDate", "endDate", "minTournaments", "tournamentNameLike"].some(key => query.has(key));
  const snapshotId = query.get("snapshot");
  let id = snapshotId;
  if (!id && !query.get("minTournaments")) {
    const { savedRankings } = await getJSON("api/saved-rankings");
    const published = savedRankings.find(item => item.isDefault);
    id = published?.id;
    if (published) fields.minTournaments.value = published.minTournaments || 3;
  }
  const liveParams = new URLSearchParams(new FormData(form));
  async function loadSystem(system) {
    const label = system === "trueskill" ? "TrueSkill" : "Colley";
    let next, description = "Live doubles";
    const params = new URLSearchParams(liveParams);
    params.set("system", system);
    if (!custom && id) {
      if (!/^\d+$/.test(id)) throw new Error("Invalid snapshot ID.");
      const { snapshot } = await getJSON("api/saved-rankings/" + id + "?limit=1&includeRecords=false&system=" + system);
      params.set("startDate", snapshot.startDate);
      params.set("endDate", snapshot.endDate);
      params.set("minTournaments", snapshot.doublesMinTournaments || snapshot.minTournaments);
      params.set("tournamentNameLike", snapshot.tournamentNameLike || "");
      if (snapshot.doubles?.system === system) {
        next = snapshot.doubles;
        description = (snapshotId ? "Saved" : "Published") + " snapshot · " + snapshot.savedRankingName +
          " · " + new Date(snapshot.generatedAt || snapshot.savedAt).toLocaleDateString() + ". Apply filters to see live results.";
      } else if (snapshot.doubles) {
        description = "Live " + label + " ratings for this period. The saved snapshot predates doubles " + label + ".";
      } else if (snapshotId) {
        throw new Error("This snapshot contains singles only.");
      } else {
        description = "Live doubles · The published snapshot contains singles only.";
      }
    }
    board = next || await getJSON("api/doubles-rankings?" + params);
    for (const field of ["system", "startDate", "endDate", "minTournaments", "tournamentNameLike"]) {
      fields[field].value = params.get(field) || "";
    }
    setMinimumDate();
    source.textContent = description;
    document.querySelector("#doubles-score").textContent = label;
    period = {startDate: fields.startDate.value, endDate: fields.endDate.value,
      tournamentNameLike: fields.tournamentNameLike.value};
    document.querySelector("#doubles-period").textContent =
      fields.startDate.value + " – " + fields.endDate.value + " · " + fields.minTournaments.value + "+ events" +
      (fields.tournamentNameLike.value ? " · " + fields.tournamentNameLike.value : "") +
      (next ? " · Snapshot" : " · Live");
    selectModel(fields.model.value);
  }
  await loadSystem(initialSystem);
  return loadSystem;
}

function pairKey(ids) {
  return JSON.stringify([...ids].sort());
}

function doublesPages(nav, items, size, render) {
  nav.hidden = items.length <= size;
  if (nav.hidden) {
    render(items, false);
    return;
  }
  nav.innerHTML = '<button type="button" class="button-secondary">Previous</button><span aria-live="polite"></span><button type="button" class="button-secondary">Next</button>';
  const [prev, label, next] = nav.children;
  let offset = 0;
  function show(delta) {
    offset += delta;
    prev.disabled = offset === 0;
    next.disabled = offset + size >= items.length;
    label.textContent = (offset + 1) + "–" + Math.min(offset + size, items.length) + " of " + items.length;
    render(items.slice(offset, offset + size), delta !== 0);
  }
  prev.onclick = () => show(-size);
  next.onclick = () => show(size);
  show(0);
}

async function loadDoublesHistory(cell, getJSON, params, entry, ranks) {
  cell.setAttribute("aria-busy", "true");
  cell.innerHTML = '<p class="muted" role="status">Loading doubles results…</p>';
  try {
    const {events} = await getJSON("api/doubles-history?" + params);
    if (!events.length) {
      cell.innerHTML = '<p class="muted">No matching sets in the current results for this period.</p>';
      return;
    }
    renderDoublesHistory(cell, events.reverse(), entry, ranks, !params.has("partnerId"));
  } catch (_) {
    cell.innerHTML = '<p role="alert">Could not load doubles results. <button type="button" class="button-secondary">Retry</button></p>';
    cell.querySelector("button").onclick = () => loadDoublesHistory(cell, getJSON, params, entry, ranks);
  } finally {
    cell.setAttribute("aria-busy", "false");
  }
}

function renderDoublesHistory(cell, events, entry, ranks, individual) {
  const opponents = new Map();
  let wins = 0, losses = 0;
  for (const event of events) {
    for (const set of event.sets) {
      const key = pairKey(set.opponentIds);
      if (!opponents.has(key)) opponents.set(key, {
        opponent: set.opponents.join(" / "), opponentRank: ranks.get(key),
        wins: 0, losses: 0, results: []
      });
      const record = opponents.get(key);
      if (set.won) {
        record.wins++;
        wins++;
      } else {
        record.losses++;
        losses++;
      }
      let group = record.results.at(-1);
      if (group?.event !== event || group.partner !== set.partner) {
        group = {event, partner: set.partner, scores: []};
        record.results.push(group);
      }
      group.scores.push(Number.isInteger(set.score) && Number.isInteger(set.against)
        ? set.score + "–" + set.against : (set.won ? "Win" : "Loss") + " (score unavailable)");
    }
  }
  const records = [...opponents.values()].sort((a, b) =>
    (a.opponentRank ?? Infinity) - (b.opponentRank ?? Infinity) ||
    (b.wins + b.losses) - (a.wins + a.losses) || a.opponent.localeCompare(b.opponent));
  const changed = wins !== entry.wins || losses !== entry.losses || events.length !== entry.events;
  cell.innerHTML = `
    ${changed ? '<p class="muted">Current results differ from the displayed ranking. Details use the latest imports for this period.</p>' : ""}
    <div class="record-split">
      <section class="doubles-opponents" aria-label="Opposing teams">
        <div></div><nav class="ranking-pagination" aria-label="Opponent pages"></nav>
      </section>
      <section class="ranking-events-panel" aria-label="Doubles events">
        <div class="ranking-h2h-heading"><strong>Events</strong><span class="muted">${events.length} in this period</span></div>
        <ul class="ranking-events-list"></ul>
        <nav class="ranking-pagination" aria-label="Event pages"></nav>
      </section>
    </div>`;
  const panel = cell.querySelector(".doubles-opponents");
  panel.classList.toggle("no-team-rank", individual);
  doublesPages(panel.querySelector("nav"), records, 8, items => {
    panel.firstElementChild.innerHTML = renderH2H(items, records.length);
    panel.querySelectorAll(".ranking-matchup-toggle").forEach((button, index) => {
      const detail = button.nextElementSibling;
      button.onclick = () => {
        detail.hidden = !detail.hidden;
        button.setAttribute("aria-expanded", String(!detail.hidden));
        if (detail.hidden || detail.childElementCount) return;
        detail.innerHTML = '<ul class="ranking-events-list"></ul><nav class="ranking-pagination" aria-label="Set pages"></nav>';
        doublesPages(detail.querySelector("nav"), items[index].results, 5, results => {
          detail.querySelector("ul").innerHTML = results.map(({event, partner, scores}) =>
            doublesEventRow(event, individual ? partner : "", scores)).join("");
        });
      };
    });
  });
  const list = cell.querySelector(".ranking-events-panel ul");
  doublesPages(list.nextElementSibling, events, 6, items => {
    list.innerHTML = items.map(event => {
      const won = event.sets.filter(set => set.won).length;
      const partners = individual ? [...new Set(event.sets.map(set => set.partner))].join(", ") : "";
      return doublesEventRow(event, partners, [won + "–" + (event.sets.length - won) + " sets"]);
    }).join("");
  });
}

function doublesEventRow(event, partner, scores) {
  return `<li><time>${escapeHTML(event.date)}</time>
    <span class="ranking-event-name">${bracketLink(event, event.name)}
      ${partner ? '<small>With ' + escapeHTML(partner) + '</small>' : ""}
    </span><span>${scores.map(score => `<strong class="ranking-matchup-set-score">${escapeHTML(score)}</strong>`).join("")}</span></li>`;
}
