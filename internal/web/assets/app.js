(() => {
  "use strict";

  const form = document.getElementById("diff-form");
  const tokenInput = document.getElementById("token");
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

  // Expand scientific notation without rounding small provider-reported costs.
  function formatCost(cost) {
    if (!Number.isFinite(cost)) return "0";
    const [decimal, exponent] = String(cost).split("e");
    if (exponent === undefined) return decimal;
    const sign = decimal.startsWith("-") ? "-" : "";
    const [whole, fraction = ""] = decimal.slice(sign.length).split(".");
    const digits = whole + fraction;
    const point = whole.length + Number(exponent);
    if (point <= 0) return sign + "0." + "0".repeat(-point) + digits;
    if (point >= digits.length) return sign + digits + "0".repeat(point - digits.length);
    return sign + digits.slice(0, point) + "." + digits.slice(point);
  }

  // Elapsed is a Go time.Duration encoded as integer nanoseconds.
  function formatElapsed(ns) {
    if (!Number.isSafeInteger(ns) || ns <= 0) return "";
    if (ns < 1e3) return `${ns}ns`;
    if (ns < 1e6) return `${ns / 1e3}µs`;
    if (ns < 1e9) return `${ns / 1e6}ms`;
    const seconds = Math.floor(ns / 1e9);
    const hours = Math.floor(seconds / 3600);
    const minutes = Math.floor(seconds / 60) % 60;
    const fraction = String(ns % 1e9).padStart(9, "0").replace(/0+$/, "");
    return `${hours ? `${hours}h` : ""}${hours || minutes ? `${minutes}m` : ""}${seconds % 60}${fraction ? `.${fraction}` : ""}s`;
  }

  function formatSummary(diff, result) {
    // Count Unicode code points like the CLI, not UTF-16 code units or bytes.
    const diffChars = Array.from(diff).length;
    const model = (typeof result.Model === "string" && result.Model.trim()) || "n/a";
    const effort = (typeof result.ReasoningEffort === "string" && result.ReasoningEffort.trim()) || "n/a";
    const tokens = Number.isSafeInteger(result.Usage?.TotalTokens) ? result.Usage.TotalTokens : 0;
    const cost = formatCost(result.Usage?.Cost);
    const elapsed = formatElapsed(result.Elapsed);
    const summary = `Diff: ${diffChars} chars | Model: ${model} (${effort}) | Tokens: ${tokens} | Cost: $${cost}`;
    return elapsed ? `${summary} | Elapsed: ${elapsed}` : summary;
  }

  function responseError(code) {
    switch (code) {
      case 401: return "The service rejected the bearer token. Check the token and try again.";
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
    generationDetails.textContent = "";
    const token = tokenInput.value.trim();
    const diff = diffInput.value;
    if (!token) {
      status.textContent = "Enter your service bearer token.";
      tokenInput.focus();
      return;
    }
    if (/[^\x21-\x7e]/.test(token)) {
      status.textContent = "The bearer token contains invalid characters. Check the token and try again.";
      tokenInput.focus();
      return;
    }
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
        headers: { "Content-Type": "application/json", Authorization: `Bearer ${token}` },
        body,
        mode: "same-origin",
        credentials: "omit",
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
      generationDetails.textContent = formatSummary(diff, result);
      generationDetails.hidden = false;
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

  generate.disabled = false;
})();
