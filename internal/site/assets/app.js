(() => {
  "use strict";

  const REGISTRY_REPO = "richardcase/satchel-registry";
  const REPO_RE = /^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/;
  const PAGE_SIZE = 60;

  const INSTALL_METHODS = {
    brew: {
      cmd: "brew install richardcase/tap/satchel",
      note: "macOS cask via richardcase/tap",
      isLink: false,
    },
    nix: {
      cmd: "nix profile install github:richardcase/satchel",
      note: "Linux & Apple Silicon flake (or run directly with nix run)",
      isLink: false,
    },
    go: {
      cmd: "go install github.com/richardcase/satchel/cmd/satchel@latest",
      note: "Requires Go 1.25+",
      isLink: false,
    },
    arch: {
      cmd: "sudo pacman -Sy satchel",
      note: "Signed pacman repo — add [richardcase] from the install guide first",
      isLink: false,
    },
    releases: {
      cmd: "https://github.com/richardcase/satchel/releases/latest",
      note: "Pre-built binaries, .deb, .rpm and .pkg.tar.zst packages",
      isLink: true,
    },
  };

  const state = {
    skills: [],
    generatedAt: "",
    query: "",
    agent: "",
    tag: "",
    curatedOnly: false,
    sort: "recommended",
    visibleCount: PAGE_SIZE,
  };

  const els = {
    grid: document.getElementById("skills-grid"),
    loadMoreWrap: document.getElementById("load-more-wrap"),
    loadMoreBtn: document.getElementById("load-more-btn"),
    empty: document.getElementById("empty-state"),
    summary: document.getElementById("results-summary"),
    generatedAt: document.getElementById("generated-at"),
    search: document.getElementById("search-input"),
    agent: document.getElementById("agent-filter"),
    sort: document.getElementById("sort-select"),
    curated: document.getElementById("curated-only"),
    activeTagWrap: document.getElementById("active-tag-wrap"),
    activeTagLabel: document.getElementById("active-tag-label"),
    clearTagBtn: document.getElementById("clear-tag-btn"),

    detailModal: document.getElementById("detail-modal"),
    closeDetailBtn: document.getElementById("close-detail-btn"),
    detailTitle: document.getElementById("detail-title"),
    detailSource: document.getElementById("detail-source"),
    detailDesc: document.getElementById("detail-description"),
    detailMeta: document.getElementById("detail-meta"),
    detailTags: document.getElementById("detail-tags"),
    detailCmd: document.getElementById("detail-install-cmd"),
    detailCopyBtn: document.getElementById("detail-copy-btn"),
    detailRepoLink: document.getElementById("detail-repo-link"),

    openSubmitBtn: document.getElementById("open-submit-btn"),
    submitModal: document.getElementById("submit-modal"),
    closeSubmitBtn: document.getElementById("close-submit-btn"),
    submitForm: document.getElementById("submit-form"),
    submitRepoInput: document.getElementById("submit-repo-input"),
    submitNotesInput: document.getElementById("submit-notes-input"),
    checkRepoBtn: document.getElementById("check-repo-btn"),
    repoCheckResult: document.getElementById("repo-check-result"),
    tomlPreview: document.getElementById("toml-preview"),
    copyTomlBtn: document.getElementById("copy-toml-btn"),
    submitPrBtn: document.getElementById("submit-pr-btn"),

    installTabs: document.querySelectorAll(".install-tab"),
    installCmd: document.getElementById("satchel-install-cmd"),
    installCopyBtn: document.getElementById("satchel-install-copy"),
    installLink: document.getElementById("satchel-install-link"),
    installNote: document.getElementById("satchel-install-note"),
  };

  function formatStars(n) {
    if (!n || n <= 0) return "";
    if (n >= 1000) return `${(n / 1000).toFixed(1).replace(/\.0$/, "")}k`;
    return String(n);
  }

  function formatRelativeDate(iso) {
    if (!iso) return "";
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return "";
    const days = Math.floor((Date.now() - d.getTime()) / 86400000);
    if (days <= 0) return "today";
    if (days === 1) return "1d ago";
    if (days < 30) return `${days}d ago`;
    const months = Math.floor(days / 30);
    if (months < 12) return `${months}mo ago`;
    return `${Math.floor(months / 12)}y ago`;
  }

  function el(tag, className, text) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = text;
    return node;
  }

  async function copyText(text, btn) {
    try {
      await navigator.clipboard.writeText(text);
      const prev = btn.textContent;
      btn.textContent = "Copied!";
      setTimeout(() => { btn.textContent = prev; }, 1400);
    } catch {
      btn.textContent = "Copy failed";
      setTimeout(() => { btn.textContent = "Copy"; }, 1400);
    }
  }

  function matches(skill) {
    if (state.curatedOnly && !skill.curated) return false;
    if (state.agent) {
      const agents = skill.agents || [];
      if (agents.length > 0 && !agents.includes(state.agent)) return false;
    }
    if (state.tag) {
      const tags = skill.tags || [];
      if (!tags.includes(state.tag)) return false;
    }
    if (state.query) {
      const terms = state.query.toLowerCase().split(/\s+/).filter(Boolean);
      const hay = [
        skill.name || "",
        skill.source || "",
        skill.description || "",
        ...(skill.tags || []),
      ].join(" ").toLowerCase();
      for (const t of terms) {
        if (!hay.includes(t)) return false;
      }
    }
    return true;
  }

  function sortSkills(list) {
    const copy = list.slice();
    const q = state.query.trim().toLowerCase();
    copy.sort((a, b) => {
      if (state.sort === "recommended") {
        if (q) {
          const sa = matchScore(a, q);
          const sb = matchScore(b, q);
          if (sa !== sb) return sb - sa;
        }
        if (Boolean(a.curated) !== Boolean(b.curated)) return a.curated ? -1 : 1;
        if ((a.stars || 0) !== (b.stars || 0)) return (b.stars || 0) - (a.stars || 0);
        return (a.name || "").localeCompare(b.name || "");
      }
      if (state.sort === "stars") {
        if ((a.stars || 0) !== (b.stars || 0)) return (b.stars || 0) - (a.stars || 0);
        return (a.name || "").localeCompare(b.name || "");
      }
      if (state.sort === "updated") {
        const ta = a.repo_updated_at ? Date.parse(a.repo_updated_at) : 0;
        const tb = b.repo_updated_at ? Date.parse(b.repo_updated_at) : 0;
        if (ta !== tb) return tb - ta;
        return (b.stars || 0) - (a.stars || 0);
      }
      return (a.name || "").localeCompare(b.name || "");
    });
    return copy;
  }

  function matchScore(skill, q) {
    const name = (skill.name || "").toLowerCase();
    if (name === q) return 4;
    if (name.startsWith(q)) return 3;
    if (name.includes(q)) return 2;
    return 1;
  }

  function openDetail(skill) {
    els.detailTitle.textContent = skill.name;
    els.detailSource.textContent = skill.source;
    els.detailDesc.textContent = skill.description;

    els.detailMeta.replaceChildren();
    if (skill.curated) els.detailMeta.appendChild(el("span", "badge badge-curated", "Curated"));
    if (skill.stars > 0) els.detailMeta.appendChild(el("span", "badge", `★ ${formatStars(skill.stars)}`));
    if (skill.license) els.detailMeta.appendChild(el("span", "badge", skill.license));
    const rel = formatRelativeDate(skill.repo_updated_at);
    if (rel) els.detailMeta.appendChild(el("span", "badge", `Updated ${rel}`));
    const agents = skill.agents && skill.agents.length > 0 ? skill.agents.join(", ") : "all agents";
    els.detailMeta.appendChild(el("span", "badge", `Agents: ${agents}`));

    els.detailTags.replaceChildren();
    for (const tag of skill.tags || []) {
      const btn = el("button", "tag-pill", `#${tag}`);
      btn.type = "button";
      btn.addEventListener("click", () => {
        setTag(tag);
        els.detailModal.close();
      });
      els.detailTags.appendChild(btn);
    }

    const cmd = `satchel install ${skill.source}`;
    els.detailCmd.textContent = cmd;
    els.detailCopyBtn.onclick = () => copyText(cmd, els.detailCopyBtn);

    const repo = skill.repo || skill.source.split("/").slice(0, 2).join("/");
    els.detailRepoLink.href = `https://github.com/${repo}`;

    els.detailModal.showModal();
  }

  function renderCard(skill) {
    const card = el("article", "skill-card");

    const top = el("div", "card-top");
    const titleBtn = el("button", "card-title", skill.name);
    titleBtn.type = "button";
    titleBtn.addEventListener("click", () => openDetail(skill));
    top.appendChild(titleBtn);

    const badges = el("div", "card-badges");
    if (skill.curated) badges.appendChild(el("span", "badge badge-curated", "Curated"));
    if (skill.stars > 0) badges.appendChild(el("span", "badge", `★ ${formatStars(skill.stars)}`));
    top.appendChild(badges);
    card.appendChild(top);

    card.appendChild(el("p", "card-source mono muted", skill.source));
    card.appendChild(el("p", "card-desc", skill.description));

    const tagRow = el("div", "tag-list");
    for (const tag of (skill.tags || []).slice(0, 5)) {
      const pill = el("button", "tag-pill", `#${tag}`);
      pill.type = "button";
      pill.addEventListener("click", () => setTag(tag));
      tagRow.appendChild(pill);
    }
    if (tagRow.childElementCount > 0) card.appendChild(tagRow);

    const installBar = el("div", "card-install");
    const cmdText = `satchel install ${skill.source}`;
    installBar.appendChild(el("code", "", cmdText));
    const copyBtn = el("button", "btn btn-ghost btn-sm", "Copy");
    copyBtn.type = "button";
    copyBtn.addEventListener("click", () => copyText(cmdText, copyBtn));
    installBar.appendChild(copyBtn);
    card.appendChild(installBar);

    return card;
  }

  function setTag(tag) {
    state.tag = tag;
    state.visibleCount = PAGE_SIZE;
    if (tag) {
      els.activeTagLabel.textContent = `#${tag}`;
      els.activeTagWrap.classList.remove("hidden");
    } else {
      els.activeTagWrap.classList.add("hidden");
    }
    render();
  }

  function render() {
    const filtered = sortSkills(state.skills.filter(matches));
    const slice = filtered.slice(0, state.visibleCount);
    els.grid.replaceChildren();
    for (const skill of slice) {
      els.grid.appendChild(renderCard(skill));
    }
    els.empty.classList.toggle("hidden", filtered.length > 0);

    const remaining = filtered.length - slice.length;
    els.loadMoreWrap.classList.toggle("hidden", remaining <= 0);
    if (remaining > 0) {
      els.loadMoreBtn.textContent = `Show more (${remaining} remaining)`;
    }

    const repos = new Set(state.skills.map((s) => s.repo || s.source.split("/").slice(0, 2).join("/")));
    els.summary.textContent = `Showing ${slice.length} of ${filtered.length} matching skills (${state.skills.length} total across ${repos.size} repositories)`;
  }

  function updateTomlPreview() {
    const repo = els.submitRepoInput.value.trim() || "owner/repo";
    els.tomlPreview.textContent = `[[repo]]\nname = "${repo}"`;
  }

  function showCheckMessage(text, kind) {
    els.repoCheckResult.textContent = text;
    els.repoCheckResult.className = `check-result check-${kind}`;
  }

  async function checkRepository() {
    const repo = els.submitRepoInput.value.trim();
    if (!REPO_RE.test(repo)) {
      showCheckMessage("Enter a valid GitHub repository in owner/repo format.", "error");
      return;
    }
    showCheckMessage("Checking repository on GitHub…", "info");
    try {
      const res = await fetch(`https://api.github.com/repos/${repo}`, {
        headers: { Accept: "application/vnd.github+json" },
      });
      if (res.status === 404) {
        showCheckMessage(`Repository "${repo}" was not found or is private.`, "error");
        return;
      }
      if (!res.ok) {
        showCheckMessage(`GitHub API returned ${res.status}. You can still submit via issue or PR.`, "warn");
        return;
      }
      const data = await res.json();
      const warnings = [];
      if (data.fork) warnings.push("repository is a fork");
      if (data.archived) warnings.push("repository is archived");
      const summary = `${data.full_name} · ★ ${data.stargazers_count}${data.license && data.license.spdx_id ? ` · ${data.license.spdx_id}` : ""}${data.description ? ` — ${data.description}` : ""}`;
      if (warnings.length > 0) {
        showCheckMessage(`${summary} (Note: ${warnings.join(", ")})`, "warn");
      } else {
        showCheckMessage(`Verified public repository: ${summary}`, "ok");
      }
    } catch {
      showCheckMessage("Could not reach GitHub API from browser. You can still submit via issue or PR.", "warn");
    }
  }

  function wireEvents() {
    els.search.addEventListener("input", (e) => { state.query = e.target.value; state.visibleCount = PAGE_SIZE; render(); });
    els.agent.addEventListener("change", (e) => { state.agent = e.target.value; state.visibleCount = PAGE_SIZE; render(); });
    els.sort.addEventListener("change", (e) => { state.sort = e.target.value; state.visibleCount = PAGE_SIZE; render(); });
    els.curated.addEventListener("change", (e) => { state.curatedOnly = e.target.checked; state.visibleCount = PAGE_SIZE; render(); });
    els.clearTagBtn.addEventListener("click", () => setTag(""));
    els.loadMoreBtn.addEventListener("click", () => { state.visibleCount += PAGE_SIZE; render(); });

    els.closeDetailBtn.addEventListener("click", () => els.detailModal.close());
    els.detailModal.addEventListener("click", (e) => {
      if (e.target === els.detailModal) els.detailModal.close();
    });

    els.openSubmitBtn.addEventListener("click", () => {
      updateTomlPreview();
      els.repoCheckResult.className = "check-result hidden";
      els.submitModal.showModal();
    });
    els.closeSubmitBtn.addEventListener("click", () => els.submitModal.close());
    els.submitModal.addEventListener("click", (e) => {
      if (e.target === els.submitModal) els.submitModal.close();
    });
    els.submitRepoInput.addEventListener("input", updateTomlPreview);
    els.checkRepoBtn.addEventListener("click", checkRepository);
    els.copyTomlBtn.addEventListener("click", () => copyText(els.tomlPreview.textContent, els.copyTomlBtn));

    els.installCopyBtn.addEventListener("click", () => copyText(els.installCmd.textContent, els.installCopyBtn));
    for (const tab of els.installTabs) {
      tab.addEventListener("click", () => {
        const method = INSTALL_METHODS[tab.dataset.method];
        if (!method) return;
        for (const t of els.installTabs) {
          const active = t === tab;
          t.classList.toggle("active", active);
          t.setAttribute("aria-selected", active ? "true" : "false");
        }
        els.installCmd.textContent = method.cmd;
        els.installNote.textContent = method.note;
        els.installCopyBtn.classList.toggle("hidden", method.isLink);
        els.installLink.classList.toggle("hidden", !method.isLink);
      });
    }

    els.submitForm.addEventListener("submit", (e) => {
      e.preventDefault();
      const repo = els.submitRepoInput.value.trim();
      if (!REPO_RE.test(repo)) {
        showCheckMessage("Enter a valid GitHub repository in owner/repo format.", "error");
        els.submitRepoInput.focus();
        return;
      }
      const notes = els.submitNotesInput.value.trim();
      const params = new URLSearchParams({
        template: "submit-repo.yml",
        title: `Submit repository: ${repo}`,
        repo,
      });
      if (notes) params.set("notes", notes);
      window.open(`https://github.com/${REGISTRY_REPO}/issues/new?${params.toString()}`, "_blank", "noopener");
    });

    els.submitPrBtn.addEventListener("click", async () => {
      const repo = els.submitRepoInput.value.trim();
      if (!REPO_RE.test(repo)) {
        showCheckMessage("Enter a valid GitHub repository in owner/repo format.", "error");
        els.submitRepoInput.focus();
        return;
      }
      updateTomlPreview();
      try {
        await navigator.clipboard.writeText(els.tomlPreview.textContent);
      } catch {
        // Best-effort clipboard copy before opening GitHub's web editor.
      }
      window.open(`https://github.com/${REGISTRY_REPO}/edit/main/sources.toml`, "_blank", "noopener");
    });
  }

  async function init() {
    wireEvents();
    try {
      const res = await fetch("./v1/index.json");
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const data = await res.json();
      state.skills = Array.isArray(data) ? data : (data.skills || []);
      state.generatedAt = data.generated_at || "";
      if (state.generatedAt) {
        const d = new Date(state.generatedAt);
        els.generatedAt.textContent = Number.isNaN(d.getTime())
          ? ""
          : `Index updated ${d.toISOString().slice(0, 16).replace("T", " ")} UTC`;
      }
      render();
    } catch (err) {
      els.summary.textContent = `Failed to load registry index (${err.message}).`;
    }
  }

  init();
})();
