import * as React from "react";

import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { cn, describedBy } from "@/lib/utils";

/**
 * The static help for a field. It sits between the label and the control, so
 * it is read before the control is used, and the control points at it with
 * `aria-describedby` (docs/design-system.md §3.7).
 */
function FieldHint({ className, ...props }: React.ComponentProps<"p">) {
  return (
    <p
      data-slot="field-hint"
      className={cn("text-sm text-muted-foreground", className)}
      {...props}
    />
  );
}

/**
 * A field's validation message. It sits below the control and is announced
 * when it appears; the control adds its id to `aria-describedby`.
 */
function FieldError({ className, ...props }: React.ComponentProps<"p">) {
  return (
    <p
      data-slot="field-error"
      role="alert"
      className={cn("text-sm text-destructive", className)}
      {...props}
    />
  );
}

type TextFieldProps = React.ComponentProps<typeof Input> & {
  id: string;
  label: React.ReactNode;
  /** `muted` (the default) under a card or dialog title; `default` alone. */
  labelTone?: React.ComponentProps<typeof Label>["tone"];
  hint?: React.ReactNode;
  /** Marks the input invalid while set. */
  error?: React.ReactNode;
};

/**
 * A labelled `Input` in the §3.7 order: label, hint, input, error. The input
 * is described by the hint, then the error. Every other prop is the input's.
 */
function TextField({
  id,
  label,
  labelTone = "muted",
  hint,
  error,
  ...props
}: TextFieldProps) {
  const hintId = `${id}-description`;
  const errorId = `${id}-error`;

  return (
    <div className="space-y-2">
      <Label htmlFor={id} tone={labelTone}>
        {label}
      </Label>
      {hint && <FieldHint id={hintId}>{hint}</FieldHint>}
      <Input
        id={id}
        aria-invalid={!!error || undefined}
        aria-describedby={describedBy(hint ? hintId : null, error ? errorId : null)}
        {...props}
      />
      {error && <FieldError id={errorId}>{error}</FieldError>}
    </div>
  );
}

export { FieldError, FieldHint, TextField };
