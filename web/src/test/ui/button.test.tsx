import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { Button, buttonVariants } from "@/components/ui/button";
import { expectNoClass } from "../helpers/dom";

// Forced colors show the transparent outline of `outline-hidden`: without a
// variant, every button would be outlined there, focused or not (§1.7).
it("hides the browser's outline only while it has keyboard focus", () => {
  const classes = buttonVariants().split(" ");

  expect(classes).toContain("focus-visible:outline-hidden");
  expect(classes).not.toContain("outline-hidden");
});

// Forced colors take the fills away, and a button without a border would be
// plain text there (§1.7). The link variants are text everywhere.
describe("Button border in forced colors", () => {
  it.each([
    "default",
    "accent",
    "destructive",
    "ghost",
    "ghost-muted",
    "ghost-destructive",
  ] as const)("gives %s one there and nowhere else", variant => {
    const classes = buttonVariants({ variant }).split(" ");

    expect(classes).toContain("forced-colors:border");
    expect(classes).not.toContain("border");
  });

  it.each(["link", "link-muted"] as const)("leaves %s as text", variant => {
    expect(buttonVariants({ variant }).split(" ")).not.toContain("forced-colors:border");
  });
});

// A native button defaults to submit. Inside a form that turned an action
// button (an invitee chip's remove in the create-room form) into a submit.
describe("Button type", () => {
  function renderInForm(button: React.ReactNode) {
    const onSubmit = vi.fn((event: React.SubmitEvent) => event.preventDefault());
    render(<form onSubmit={onSubmit}>{button}</form>);
    return onSubmit;
  }

  it("is a plain button unless told otherwise, so it never submits its form", () => {
    const onClick = vi.fn();
    const onSubmit = renderInForm(<Button onClick={onClick}>Remove</Button>);

    const button = screen.getByRole("button", { name: "Remove" });
    expect(button).toHaveAttribute("type", "button");
    fireEvent.click(button);

    expect(onClick).toHaveBeenCalledOnce();
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it("submits its form when it says type=submit", () => {
    const onSubmit = renderInForm(<Button type="submit">Save</Button>);

    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    expect(onSubmit).toHaveBeenCalledOnce();
  });

  it("gives an asChild element no type of its own", () => {
    render(
      <Button asChild>
        <a href="/movies">Movies</a>
      </Button>,
    );

    expect(screen.getByRole("link", { name: "Movies" })).not.toHaveAttribute("type");
  });
});

// A disabled primary button used to be the same glacier at half opacity, which
// still read as a live action next to a real one (design-system §1.6).
describe("Button disabled styling", () => {
  it.each(["default", "accent"] as const)(
    "swaps the %s fill for the muted surface when disabled",
    variant => {
      render(
        <Button variant={variant} disabled>
          Send Request
        </Button>,
      );

      const button = screen.getByRole("button", { name: "Send Request" });
      expect(button).toBeDisabled();
      expect(button).toHaveClass(
        "disabled:bg-muted",
        "disabled:text-muted-foreground",
        "disabled:opacity-100",
      );
      // The base opacity is overridden, not stacked on top of the muted fill.
      expect(button).not.toHaveClass("disabled:opacity-50");
    },
  );

  it("keeps the base half-opacity for outline and ghost buttons", () => {
    render(
      <>
        <Button variant="outline" disabled>
          Reset
        </Button>
        <Button variant="ghost" disabled>
          Dismiss
        </Button>
      </>,
    );

    for (const name of ["Reset", "Dismiss"]) {
      const button = screen.getByRole("button", { name });
      expect(button).toHaveClass("disabled:opacity-50");
      expect(button).not.toHaveClass("disabled:bg-muted");
    }
  });
});

// Sizes carry no radius of their own: the base rounds every button and the
// pill shape alone overrides it.
describe("Button pill shape", () => {
  it.each(["default", "sm", "lg"] as const)("stays rounded-full at size %s", size => {
    render(
      <Button variant="accent" shape="pill" size={size}>
        Play
      </Button>,
    );

    const button = screen.getByRole("button", { name: "Play" });
    expect(button).toHaveAttribute("data-shape", "pill");
    expect(button).toHaveClass("rounded-full");
    expect(button).not.toHaveClass("rounded-md");
  });

  it.each(["accent", "outline", "ghost"] as const)(
    "applies to the %s variant without changing its colours",
    variant => {
      render(
        <>
          <Button variant={variant} shape="pill">
            Pill
          </Button>
          <Button variant={variant}>Square</Button>
        </>,
      );

      const pill = screen.getByRole("button", { name: "Pill" });
      const square = screen.getByRole("button", { name: "Square" });
      const withoutRadius = (button: HTMLElement) =>
        button.className
          .split(" ")
          .filter(name => !name.startsWith("rounded-"))
          .sort();
      expect(withoutRadius(pill)).toEqual(withoutRadius(square));
      expect(square).toHaveClass("rounded-md");
    },
  );
});

// The looks call sites used to assemble from an outline or ghost button and a
// handful of classes (design-system §1.6).
describe("Button quiet variants", () => {
  // The quiet second action (Cancel, Reset, Start over) is plain outline.
  // A muted fill with muted text was tried for it and dropped: in the light
  // theme it read as a disabled primary button.
  it("gives the quiet second action the outline look, unlike a disabled primary", () => {
    render(
      <>
        <Button variant="outline">Cancel</Button>
        <Button disabled>Add</Button>
      </>,
    );

    const cancel = screen.getByRole("button", { name: "Cancel" });
    expect(cancel).toHaveClass("border", "bg-background", "text-foreground");
    expectNoClass(cancel, "bg-muted", "text-muted-foreground");
    expect(screen.getByRole("button", { name: "Add" })).toHaveClass(
      "disabled:bg-muted",
      "disabled:text-muted-foreground",
    );
  });

  it("rests a ghost-muted button in the muted text colour", () => {
    render(
      <Button variant="ghost-muted" size="icon" aria-label="Toggle theme" />,
    );

    const button = screen.getByRole("button", { name: "Toggle theme" });
    expect(button).toHaveClass(
      "text-muted-foreground",
      "hover:bg-accent",
      "hover:text-foreground",
    );
    expectNoClass(button, "border", "bg-muted");
  });

  it("warns on hover for a ghost-destructive button", () => {
    render(
      <Button variant="ghost-destructive" size="icon" aria-label="Delete" />,
    );

    const button = screen.getByRole("button", { name: "Delete" });
    expect(button).toHaveClass("text-muted-foreground", "hover:text-destructive");
    expectNoClass(button, "hover:text-foreground", "text-destructive");
  });

  it("outlines a destructive action in its colour", () => {
    render(<Button variant="outline-destructive">Revoke</Button>);

    const button = screen.getByRole("button", { name: "Revoke" });
    expect(button).toHaveClass(
      "border-destructive/50",
      "text-destructive",
      "hover:bg-destructive/10",
    );
    expect(button).not.toHaveClass("bg-destructive");
  });

  // It was assembled on top of outline, whose dark fill, border and text
  // outrank a plain colour class: in the dark theme the button was not
  // destructive at all.
  it("keeps the destructive colour in the dark theme", () => {
    render(<Button variant="outline-destructive">Revoke</Button>);

    const button = screen.getByRole("button", { name: "Revoke" });
    // Its colours hold in both themes; dark only clears the fill and deepens
    // the hover tint.
    expect(button).toHaveClass(
      "border-destructive/50",
      "text-destructive",
      "dark:bg-transparent",
      "dark:hover:bg-destructive/20",
    );
    expectNoClass(
      button,
      "dark:text-foreground",
      "dark:border-border",
      "dark:bg-muted/90",
      "dark:hover:text-foreground",
    );
  });
});

// buttonVariants styles elements that are not a Button (links, Radix
// triggers), often with no cn() around it, so the string it returns must
// already be merged: one class per property, the later source winning.
describe("buttonVariants", () => {
  const classesOf = (value: string) => value.split(" ");

  it("defaults to the default variant at the default size", () => {
    expect(buttonVariants()).toBe(
      buttonVariants({ variant: "default", size: "default" }),
    );
    expect(classesOf(buttonVariants())).toEqual(
      expect.arrayContaining(["bg-primary", "h-9", "rounded-md"]),
    );
  });

  it("lets the size's gap replace the base gap", () => {
    const classes = classesOf(buttonVariants({ variant: "outline", size: "sm" }));

    expect(classes).toContain("gap-1.5");
    expect(classes).not.toContain("gap-2");
  });

  it("lets className win over the variant and the size", () => {
    const classes = classesOf(
      buttonVariants({ variant: "outline", size: "lg", className: "h-12 bg-card" }),
    );

    expect(classes).toEqual(expect.arrayContaining(["h-12", "bg-card"]));
    expect(classes).not.toContain("h-10");
    expect(classes).not.toContain("bg-background");
  });

  // Hero actions and full-screen status calls to action are 44 px, the touch
  // target minimum, from the size itself rather than a min-height override.
  it("makes xl the 44 px call-to-action size", () => {
    const classes = classesOf(buttonVariants({ size: "xl", shape: "pill" }));

    expect(classes).toContain("h-11");
    expect(classes).toContain("rounded-full");
    expect(classes).not.toContain("h-10");
  });

  // A text button: no box of its own, as tall as its text. The muted link
  // keeps the regular weight of the back links it stands beside.
  it("makes the link variants plain text at the inline size", () => {
    const link = classesOf(buttonVariants({ variant: "link", size: "inline" }));
    expect(link).toEqual(expect.arrayContaining(["text-primary", "hover:underline", "p-0"]));
    expect(link.some(name => /^h-\d/.test(name))).toBe(false);
    expect(link).not.toContain("px-4");

    const muted = classesOf(buttonVariants({ variant: "link-muted", size: "inline" }));
    expect(muted).toEqual(
      expect.arrayContaining(["text-muted-foreground", "hover:text-primary", "font-normal"]),
    );
    expect(muted).not.toContain("font-medium");
  });

  it("never repeats a class", () => {
    for (const variant of [
      "default",
      "destructive",
      "outline",
      "ghost",
      "accent",
      "outline-destructive",
      "ghost-muted",
      "ghost-destructive",
      "link",
      "link-muted",
    ] as const) {
      for (const size of ["default", "sm", "lg", "xl", "icon", "icon-sm", "inline"] as const) {
        const classes = classesOf(buttonVariants({ variant, size }));

        expect(new Set(classes).size).toBe(classes.length);
      }
    }
  });
});
