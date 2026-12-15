import * as React from "react";

import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { cn, describedBy } from "@/lib/utils";

/** Between label and control, so it is read first (§3.7). */
function FieldHint({ className, ...props }: React.ComponentProps<"p">) {
  return (
    <p
      data-slot="field-hint"
      className={cn("text-sm text-muted-foreground", className)}
      {...props}
    />
  );
}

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
  labelTone?: React.ComponentProps<typeof Label>["tone"];
  hint?: string;
  error?: string;
};

/**
 * The §3.7 order: label, hint, input, error. Other props go to the input,
 * which is the glass field unless told otherwise.
 */
function TextField({
  id,
  label,
  labelTone = "muted",
  hint,
  error,
  variant = "glass",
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
        variant={variant}
        aria-required={props.required || undefined}
        {...props}
        id={id}
        aria-invalid={!!error || undefined}
        aria-describedby={describedBy(hint ? hintId : null, error ? errorId : null)}
      />
      {error && <FieldError id={errorId}>{error}</FieldError>}
    </div>
  );
}

export { FieldError, FieldHint, TextField };
