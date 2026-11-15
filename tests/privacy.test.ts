import { describe, it, expect } from "vitest";
import { stripPrivate, hasPrivateTags, isLocalOnly, isEmbeddable } from "../src/core/privacy";

describe("stripPrivate", () => {
  it("strips <private> tags", () => {
    expect(stripPrivate("Before <private>SECRET</private> after"))
      .toBe("Before [REDACTED] after");
  });

  it("strips <secret> tags", () => {
    expect(stripPrivate("key: <secret>sk-abc123</secret>"))
      .toBe("key: [REDACTED]");
  });

  it("strips <token> tags", () => {
    expect(stripPrivate("auth: <token>bearer-xyz</token>"))
      .toBe("auth: [REDACTED]");
  });

  it("strips multiple tags in one pass", () => {
    const result = stripPrivate(
      "a <private>X</private> b <secret>Y</secret> c"
    );
    expect(result).toBe("a [REDACTED] b [REDACTED] c");
  });

  it("handles multiline private blocks", () => {
    const result = stripPrivate("start\n<private>\nline1\nline2\n</private>\nend");
    expect(result).toBe("start\n[REDACTED]\nend");
  });

  it("is case-insensitive on tag names", () => {
    expect(stripPrivate("<PRIVATE>data</PRIVATE>")).toBe("[REDACTED]");
  });

  it("leaves clean text unchanged", () => {
    expect(stripPrivate("no private data here")).toBe("no private data here");
  });

  it("returns empty string for fully redacted input", () => {
    expect(stripPrivate("<private>everything</private>")).toBe("[REDACTED]");
  });
});

describe("hasPrivateTags", () => {
  it("detects private tags", () => {
    expect(hasPrivateTags("hello <private>x</private>")).toBe(true);
  });
  it("returns false for clean text", () => {
    expect(hasPrivateTags("clean text")).toBe(false);
  });
});

describe("privacy tiers", () => {
  it("isLocalOnly — local, session, redacted are not synced to cloud", () => {
    expect(isLocalOnly("local")).toBe(true);
    expect(isLocalOnly("session")).toBe(true);
    expect(isLocalOnly("redacted")).toBe(true);
    expect(isLocalOnly("public")).toBe(false);
  });

  it("isEmbeddable — redacted and session are not vectorized", () => {
    expect(isEmbeddable("public")).toBe(true);
    expect(isEmbeddable("local")).toBe(true);
    expect(isEmbeddable("redacted")).toBe(false);
    expect(isEmbeddable("session")).toBe(false);
  });
});
