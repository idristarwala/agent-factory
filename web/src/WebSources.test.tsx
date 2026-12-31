import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { WebSources } from "./WebSources";

afterEach(cleanup);

describe("WebSources", () => {
  it("links the cited pages and keeps suggestions in a sandbox without scripts", () => {
    render(
      <WebSources
        proposal={{
          web_sources: [
            { id: "web_1_1", url: "https://news.example/recall", title: "news.example", passages: ["Recalled on 3 May."] },
            { id: "web_1_2", url: "javascript:alert(1)", title: "bad" },
          ],
          web_suggestions: ["<a href='https://google.com/search?q=recall'>recall</a>"],
        }}
      />,
    );
    expect(screen.getAllByRole("link")).toHaveLength(1);
    expect(screen.getByRole("link", { name: "news.example" }).getAttribute("href")).toBe("https://news.example/recall");
    expect(screen.getByText("Recalled on 3 May.")).toBeTruthy();
    const frame = screen.getByTitle("Google search suggestions");
    expect(frame.getAttribute("sandbox")).not.toContain("allow-scripts");
    expect(frame.getAttribute("srcdoc")).toContain("google.com/search");
  });

  it("shows nothing when no page was cited", () => {
    const { container } = render(<WebSources proposal={{}} />);
    expect(container.innerHTML).toBe("");
  });
});
