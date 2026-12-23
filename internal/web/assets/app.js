(() => {
  "use strict";

  const form = document.getElementById("diff-form");
  const signOut = document.getElementById("sign-out");
  const diffInput = document.getElementById("diff");
  const generate = document.getElementById("generate");
  const copy = document.getElementById("copy");
  const status = document.getElementById("status");
  const message = document.getElementById("message");
  const confidence = document.getElementById("confidence");
  const generationDetails = document.getElementById("generation-details");
  const confidenceScore = document.getElementById("confidence-score");
  const confidenceMeter = document.getElementById("confidence-meter");
  const confidenceDetail = document.getElementById("confidence-detail");
  const formatConfidence = new Intl.NumberFormat(undefined, { style: "percent", maximumFractionDigits: 1 });

  const formatInteger = new Intl.NumberFormat("en-US", { maximumFractionDigits: 0 });
  const formatSmallCost = new Intl.NumberFormat("en-US", {
    style: "currency", currency: "USD", minimumFractionDigits: 0, maximumFractionDigits: 5,
  });
  const formatStandardCost = new Intl.NumberFormat("en-US", {
    style: "currency", currency: "USD", minimumFractionDigits: 2, maximumFractionDigits: 4,
  });

  function formatCost(cost, model) {
    if (!Number.isFinite(cost) || cost < 0) return "n/a";
    if (cost === 0) return model.endsWith(":free") ? "Free" : "$0.00";
    return (cost < 0.01 ? formatSmallCost : formatStandardCost).format(cost);
  }

  // Elapsed is a Go time.Duration encoded as integer nanoseconds.
  function formatElapsed(ns) {
    if (!Number.isSafeInteger(ns) || ns <= 0) return "";
    if (ns < 1e9) return `${Math.round(ns / 1e6)}ms`;
    const seconds = ns / 1e9;
    if (seconds < 60) return `${seconds.toFixed(1)}s`;
    const rounded = Math.round(seconds);
    return `${Math.floor(rounded / 60)}m ${rounded % 60}s`;
  }

  function generationStat(label, ...values) {
    const item = document.createElement("div");
    item.className = "generation-stat";
    const caption = document.createElement("dt");
    caption.className = "generation-stat__label";
    caption.textContent = label;
    const value = document.createElement("dd");
    value.className = "generation-stat__value";
    value.append(...values);
    item.append(caption, value);
    return item;
  }

  function renderGenerationStats(diff, result) {
    // Count Unicode code points like the CLI, not UTF-16 code units or bytes.
    const diffChars = Array.from(diff).length;
    const model = (typeof result.Model === "string" && result.Model.trim()) || "n/a";
    const effort = (typeof result.ReasoningEffort === "string" && result.ReasoningEffort.trim()) || "n/a";
    const tokens = result.Usage?.TotalTokens;
    const elapsed = formatElapsed(result.Elapsed);

    const modelName = document.createElement("span");
    modelName.className = "generation-stat__model-name";
    modelName.textContent = model;
    modelName.title = model;

    const effortPill = document.createElement("span");
    effortPill.className = "generation-stat__effort";
    effortPill.textContent = effort;
    effortPill.title = `Configured reasoning effort: ${effort}`;

    const modelItem = generationStat("Model", modelName, effortPill);
    modelItem.classList.add("generation-stat--model");
    const items = [
      generationStat("Diff", `${formatInteger.format(diffChars)} chars`),
      modelItem,
      generationStat("Tokens", Number.isSafeInteger(tokens) && tokens >= 0 ? formatInteger.format(tokens) : "n/a"),
      generationStat("Cost", formatCost(result.Usage?.Cost, model)),
    ];
    if (elapsed) items.push(generationStat("Elapsed", elapsed));
    generationDetails.replaceChildren(...items);
    generationDetails.hidden = false;
  }

  function responseError(code) {
    switch (code) {
      case 401: return "Your session has expired. Sign in again to generate a commit message; your diff is still here.";
      case 400: return "The service rejected the diff. Check that it is not empty and try again.";
      case 413: return "The diff is too large. Send a smaller diff.";
      case 429: return "Too many requests. Wait a moment and try again.";
      case 502: return "The frontend could not get a usable response from the commit API. Try again later.";
      case 504: return "Generation timed out. Try again or send a smaller diff.";
      default: return `Generation failed (HTTP ${code}). Try again.`;
    }
  }

  function showConfidence(score) {
    if (!Number.isFinite(score) || score < 0 || score > 1) {
      confidenceScore.textContent = "Unavailable";
      confidenceDetail.textContent = "The service did not return a valid confidence score.";
      confidenceMeter.hidden = true;
    } else {
      // Match the four diff-clarity tiers in prompt_ai.go using the unrounded score.
      let tier, label, detail;
      if (score >= 0.85) {
        [tier, label, detail] = ["high", "High", "The model found one clear intent and an explicit reason for the change."];
      } else if (score >= 0.65) {
        [tier, label, detail] = ["moderate", "Moderate", "The change looks clear, but the model may have inferred why it was made."];
      } else if (score >= 0.40) {
        [tier, label, detail] = ["low", "Low", "The model found the scope or intent unclear, or context may be missing."];
      } else {
        [tier, label, detail] = ["very-low", "Very low", "The diff may be incomplete or hard to interpret, so the intent may be guesswork."];
      }
      const summary = `${formatConfidence.format(score)} — ${label}`;
      confidenceScore.textContent = summary;
      confidenceDetail.textContent = detail;
      confidenceMeter.value = score;
      confidenceMeter.dataset.tier = tier;
      confidenceMeter.setAttribute("aria-valuetext", summary);
      confidenceMeter.hidden = false;
    }
    confidence.hidden = false;
  }

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (generate.disabled) return;

    message.textContent = "";
    message.hidden = true;
    copy.hidden = true;
    confidence.hidden = true;
    generationDetails.hidden = true;
    generationDetails.replaceChildren();
    const diff = diffInput.value;
    if (!diff.trim()) {
      status.textContent = "Paste a non-empty Git diff.";
      diffInput.focus();
      return;
    }

    // Keep the original diff intact and measure the actual encoded request.
    const body = JSON.stringify({ diff });
    const maxBytes = Number(form.dataset.maxBytes);
    if (new TextEncoder().encode(body).length > maxBytes) {
      status.textContent = `The encoded diff exceeds ${maxBytes / 1024} KiB. Send a smaller diff.`;
      diffInput.focus();
      return;
    }

    generate.disabled = true;
    status.textContent = "Generating a commit message…";
    try {
      const response = await fetch(form.dataset.endpoint, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body,
        mode: "same-origin",
        credentials: "same-origin",
        redirect: "error",
        cache: "no-store",
      });
      if (!response.ok) {
        status.textContent = responseError(response.status);
        return;
      }

      const result = await response.json().catch(() => null);
      const envelope = result?.Envelope;
      const findings = envelope?.findings;
      if (!Array.isArray(findings) || findings.length !== 1 || typeof findings[0] !== "string" || !findings[0].trim()) {
        status.textContent = "The service returned an invalid commit message. Try again.";
        return;
      }

      message.textContent = findings[0];
      message.hidden = false;
      copy.hidden = typeof navigator.clipboard?.writeText !== "function";
      renderGenerationStats(diff, result);
      showConfidence(envelope.confidence);
      status.textContent = "Message ready to review.";
    } catch {
      status.textContent = "Could not reach the service. Check your connection and try again.";
    } finally {
      generate.disabled = false;
    }
  });

  copy.addEventListener("click", async () => {
    const text = message.textContent;
    try {
      await navigator.clipboard.writeText(text);
      if (!message.hidden && message.textContent === text) status.textContent = "Message copied.";
    } catch {
      if (!message.hidden && message.textContent === text) status.textContent = "Could not copy automatically. Select the message and copy it manually.";
    }
  });

  signOut?.addEventListener("click", async () => {
    signOut.disabled = true;
    try {
      const response = await fetch("/auth/logout", {
        method: "POST",
        mode: "same-origin",
        credentials: "same-origin",
        redirect: "error",
        cache: "no-store",
      });
      if (!response.ok) {
        status.textContent = "Could not sign out. Try again.";
        signOut.disabled = false;
        return;
      }
      window.location.assign("/auth/signed-out");
    } catch {
      status.textContent = "Could not sign out. Check your connection and try again.";
      signOut.disabled = false;
    }
  });

  generate.disabled = false;
})();
