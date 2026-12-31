import type { Row } from "./types";

/** The names the server tries when nobody says which column holds the answer. */
const answerNames = ["expected", "answer", "decision", "outcome", "label", "result"];

/** Splits CSV text into cells. Quoted cells can hold commas, quotes and line breaks. */
export function csvCells(text: string): string[][] {
  const rows: string[][] = [];
  let row: string[] = [];
  let cell = "";
  let quoted = false;
  const endRow = () => {
    row.push(cell);
    if (row.length > 1 || row[0] !== "") {
      rows.push(row);
    }
    row = [];
    cell = "";
  };
  for (let i = 0; i < text.length; i++) {
    const char = text[i];
    if (quoted) {
      if (char !== '"') {
        cell += char;
      } else if (text[i + 1] === '"') {
        cell += '"';
        i++;
      } else {
        quoted = false;
      }
    } else if (char === '"' && cell === "") {
      quoted = true;
    } else if (char === ",") {
      row.push(cell);
      cell = "";
    } else if (char === "\n") {
      endRow();
    } else if (char !== "\r") {
      cell += char;
    }
  }
  if (quoted) {
    throw new Error("A quoted cell in this file never ends.");
  }
  if (cell !== "" || row.length > 0) {
    endRow();
  }
  return rows;
}

/** Same reading as the command line: a code such as 00123 stays text. */
function csvValue(raw: string): unknown {
  const text = raw.trim();
  if (text === "") {
    return null;
  }
  if (String(Number(text)) === text && Number.isFinite(Number(text))) {
    return Number(text);
  }
  const lower = text.toLowerCase();
  return lower === "true" ? true : lower === "false" ? false : text;
}

function fromCSV(text: string): Row[] {
  const [names, ...rows] = csvCells(text);
  if (!names || rows.length === 0) {
    throw new Error("This file needs a first row with column names, and at least one example.");
  }
  return rows.map((cells, index) => {
    if (cells.length !== names.length) {
      throw new Error(`Example ${index + 1} has ${cells.length} cells, but there are ${names.length} column names.`);
    }
    return Object.fromEntries(names.map((name, i) => [name.trim(), csvValue(cells[i])]));
  });
}

function fromJSON(text: string): Row[] {
  let found: unknown;
  try {
    found = JSON.parse(text);
  } catch {
    try {
      found = text
        .split("\n")
        .filter((line) => line.trim())
        .map((line) => JSON.parse(line) as unknown);
    } catch {
      throw new Error("This file could not be read. Use a CSV file, or JSON with one record for each example.");
    }
  }
  const rows = Array.isArray(found) ? found : [found];
  if (rows.length === 0 || rows.some((row) => row === null || typeof row !== "object" || Array.isArray(row))) {
    throw new Error("This file needs one record for each example.");
  }
  return rows as Row[];
}

export function readExamples(name: string, raw: string): Row[] {
  const text = raw.replace(/^\ufeff/, "").trim();
  if (!text) {
    throw new Error("This file is empty.");
  }
  return /\.csv$/i.test(name) ? fromCSV(text) : fromJSON(text);
}

/** Records written for the factory already say which part is the answer. */
export function isLabeled(row: Row): boolean {
  const { input, evidence, observations } = row;
  // A spreadsheet can have a plain column with one of these names. That is not such a record.
  const shaped = (input == null || (typeof input === "object" && !Array.isArray(input))) && [evidence, observations].every((list) => list == null || Array.isArray(list));
  return "expected" in row && shaped && (input != null || evidence != null || observations != null);
}

export function columnsOf(rows: Row[]): string[] {
  return [...new Set(rows.flatMap((row) => Object.keys(row)))];
}

export function likelyAnswer(columns: string[]): string {
  return answerNames.find((name) => columns.includes(name)) ?? columns.find((column) => answerNames.includes(column.toLowerCase())) ?? "";
}

export function withAnswer(rows: Row[], column: string): Row[] {
  return rows.filter((row) => row[column] !== null && row[column] !== undefined && row[column] !== "");
}
