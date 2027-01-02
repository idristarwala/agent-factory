export function displayValue(value: unknown): string {
  if (value == null) {
    return "none";
  }
  if (typeof value === "string" || typeof value === "number" || typeof value === "boolean") {
    return String(value);
  }
  if (Array.isArray(value)) {
    if (value.length === 0) {
      return "none";
    }
    return value
      .map((item, index) => {
        if (item && typeof item === "object" && !Array.isArray(item)) {
          return `item ${index + 1}: ${displayValue(item)}`;
        }
        return displayValue(item);
      })
      .join("; ");
  }
  if (typeof value === "object") {
    const entries = Object.entries(value as Record<string, unknown>);
    if (entries.length === 0) {
      return "none";
    }
    return entries.map(([key, item]) => `${key} ${displayValue(item)}`).join(", ");
  }
  return String(value);
}

export function confidenceLabel(doubt: unknown): string {
  const n = typeof doubt === "number" ? doubt : Number(doubt);
  if (!Number.isFinite(n)) {
    return "Confidence was not recorded";
  }
  if (n <= 0.2) {
    return "The system is fairly sure";
  }
  if (n <= 0.5) {
    return "The system is somewhat unsure";
  }
  return "The system is unsure and wants a person to decide";
}

export function evidenceLabel(status: unknown): string {
  switch (String(status ?? "")) {
    case "present":
      return "Found";
    case "absent":
      return "Looked up and not there";
    case "unknown":
      return "Could not tell";
    case "failed":
      return "Lookup failed";
    default:
      return String(status ?? "unknown");
  }
}

export function checkLabel(finding: unknown): string {
  switch (String(finding ?? "")) {
    case "passed":
      return "Passed";
    case "failed":
      return "Failed";
    case "could_not_tell":
      return "Could not tell";
    default:
      return String(finding ?? "not run");
  }
}

export function lessonStateLabel(state: unknown): string {
  switch (String(state ?? "")) {
    case "captured":
      return "Captured from feedback";
    case "understood":
      return "Understood";
    case "under_assessment":
      return "Waiting for assessment";
    case "on_trial":
      return "On trial";
    case "held":
      return "Held";
    case "active":
      return "Active";
    case "paused":
      return "Paused";
    case "closed":
      return "Closed";
    default:
      return String(state ?? "unknown");
  }
}

export function scopeLines(scope: Record<string, unknown> | undefined): string[] {
  if (!scope || Object.keys(scope).length === 0) {
    return ["This lesson applies to every case in the domain."];
  }
  if (Object.keys(scope).length === 1 && String(scope.kind ?? "") === "all") {
    return ["This lesson applies to every case in the domain."];
  }
  return Object.entries(scope).map(([key, value]) => `${plainKey(key)}: ${displayValue(value)}`);
}

export function caseConditionLabel(condition: unknown): string {
  switch (String(condition ?? "")) {
    case "in_progress":
      return "In progress";
    case "waiting_for_person":
      return "Waiting for a person";
    case "waiting_for_outside":
      return "Waiting for an outside system";
    case "completed":
      return "Completed";
    case "failed":
      return "Failed";
    case "cancelled":
      return "Cancelled";
    default:
      return String(condition ?? "Unknown");
  }
}

export function actionStateLabel(state: unknown): string {
  switch (String(state ?? "")) {
    case "proposed":
      return "Previewed";
    case "pending_second_approval":
      return "Waiting for a second person";
    case "authorized":
      return "Approved, not yet sent";
    case "void":
      return "Cancelled";
    case "sent":
      return "Sent";
    case "confirmed":
      return "Confirmed";
    case "did_not_happen":
      return "Did not happen";
    case "unknown":
      return "Outcome unknown";
    case "undone":
      return "Undone";
    default:
      return String(state ?? "Unknown");
  }
}

export function assessmentLabel(value: unknown): string {
  switch (String(value ?? "")) {
    case "passed_no_regressions":
      return "Held-out cases stayed correct";
    case "passed_bounded_harm":
      return "A few held-out cases got worse, within the allowed limit";
    case "supports":
      return "Held-out cases support this lesson";
    case "inconclusive":
      return "Not enough held-out cases to decide";
    case "failed":
      return "Held-out cases got worse";
    case "not run yet":
      return "Not run yet";
    default:
      return displayValue(value ?? "not run yet");
  }
}

function plainKey(key: string): string {
  return key.replace(/_/g, " ");
}
