async function loadDoublesRankings(summary, getJSON) {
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
  fields.minTournaments.value = query.get("minTournaments") || 5;
  fields.tournamentNameLike.value = query.get("tournamentNameLike") || "";
  function setMinimumDate() {
    fields.endDate.min = fields.startDate.value;
  }
  setMinimumDate();
  fields.startDate.addEventListener("input", setMinimumDate);
  let board;
  const unique = document.querySelector("#unique-teams");
  const search = document.querySelector("#find-doubles");
  unique.checked = query.get("unique") === "1";
  const help = {
    skill: "Team skill combines both partners’ doubles ratings across all teammates.",
    partnership: "Partnership counts only sets these two players played together.",
    individual: "Players are rated on doubles sets across all partners. Singles results have no effect."
  };
  function selectModel(model) {
    const individual = model === "individual";
    fields.model.value = model;
    unique.parentElement.hidden = individual;
    document.querySelector("#participant-label").textContent = individual ? "Player" : "Team";
    document.querySelector("#minimum-label").textContent = individual ? "Min. events per player" : "Min. events together";
    const resetParams = new URLSearchParams({league: activeLeague, format: "doubles", model});
    if (unique.checked) resetParams.set("unique", "1");
    reset.search = resetParams;
    buttons.forEach(button => button.setAttribute("aria-pressed", String(button.dataset.model === model)));
    explanation.textContent = help[model] + (!individual && unique.checked
      ? " Starting at #1, teams with either player already listed are skipped." : "");
    if (!board) return;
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
    let ordered = individual ? board.individuals : [...board.teams].sort((a, b) =>
      b[model] - a[model] || JSON.stringify(a.ids).localeCompare(JSON.stringify(b.ids), "en"));
    if (!individual && unique.checked) {
      const seen = new Set();
      ordered = ordered.filter(team => {
        if (team.ids.some(id => seen.has(id))) return false;
        team.ids.forEach(id => seen.add(id));
        return true;
      });
    }
    const term = search.value.toLowerCase().trim();
    for (const [index, entry] of ordered.entries()) {
      const name = individual ? entry.name : entry.players.join(" / ");
      if (!name.toLowerCase().includes(term)) continue;
      const row = rows.insertRow();
      const percentage = (100 * entry.wins / (entry.wins + entry.losses)).toFixed(1) + "%";
      for (const value of [index + 1, name, entry[individual ? "skill" : model].toFixed(2),
        entry.wins + "–" + entry.losses, entry.events, percentage]) {
        row.insertCell().textContent = value;
      }
      row.cells[3].dataset.percentage = percentage;
    }
    const total = individual ? board.individuals.length : board.teams.length;
    const count = rows.rows.length;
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
  if (!custom) {
    let id = snapshotId;
    if (!id) {
      const { savedRankings } = await getJSON("api/saved-rankings");
      id = savedRankings.find(item => item.isDefault)?.id;
    }
    if (id) {
      if (!/^\d+$/.test(id)) throw new Error("Invalid snapshot ID.");
      const { snapshot } = await getJSON("api/saved-rankings/" + id + "?limit=1&includeRecords=false");
      if (snapshot.doubles) {
        board = snapshot.doubles;
        fields.startDate.value = snapshot.startDate;
        fields.endDate.value = snapshot.endDate;
        fields.minTournaments.value = snapshot.doublesMinTournaments;
        fields.tournamentNameLike.value = snapshot.tournamentNameLike || "";
        setMinimumDate();
        source.textContent = (snapshotId ? "Saved" : "Published") + " snapshot · " + snapshot.savedRankingName +
          " · " + new Date(snapshot.savedAt).toLocaleDateString() + ". Apply filters to see live results.";
      } else if (snapshotId) {
        throw new Error("This snapshot contains singles only.");
      } else {
        source.textContent = "Live doubles · The published snapshot contains singles only.";
      }
    }
  }
  if (!board) {
    if (!source.textContent) source.textContent = "Live doubles";
    const params = new URLSearchParams(new FormData(form));
    board = await getJSON("api/doubles-rankings?" + params);
  }
  document.querySelector("#doubles-period").textContent =
    fields.startDate.value + " – " + fields.endDate.value + " · " + fields.minTournaments.value + "+ events" +
    (fields.tournamentNameLike.value ? " · " + fields.tournamentNameLike.value : "") +
    (source.textContent.startsWith("Live") ? " · Live" : " · Snapshot");
  selectModel(fields.model.value);
}
