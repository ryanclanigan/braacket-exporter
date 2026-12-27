const leagueChoice = document.querySelector("#league-choice");
const activeLeague = new URL(location.href).searchParams.get("league") || "comelee";
leagueChoice.value = activeLeague;
leagueChoice.addEventListener("change", () => {
  const url = new URL(location.href);
  url.searchParams.set("league", leagueChoice.value);
  location.assign(url);
});
const publicLink = document.querySelector("#league-ranking");
if (publicLink) publicLink.href = "ranking?league=" + encodeURIComponent(activeLeague);

async function leagueFetch(path, options = {}) {
  const url = new URL(path, document.baseURI);
  url.searchParams.set("league", activeLeague);
  const headers = new Headers(options.headers);
  if (options.method && options.method !== "GET") headers.set("X-Tourknee-Admin", "1");
  const response = await fetch(url, { ...options, headers });
  if (response.status === 401 && publicLink) location.reload();
  return response;
}
