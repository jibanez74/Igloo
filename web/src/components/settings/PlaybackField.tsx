import type { ReactNode } from "react";
import { FieldHint } from "@/components/ui/field";
import { Label } from "@/components/ui/label";

type PlaybackFieldProps = {
  htmlFor: string;
  label: string;
  hintId: string;
  hint: string;
  children: ReactNode;
};

export default function PlaybackField({
  htmlFor,
  label,
  hintId,
  hint,
  children,
}: PlaybackFieldProps) {
  return (
    <div className="grid gap-2 py-5 first:pt-0 last:pb-0">
      <div className="max-w-2xl">
        <Label htmlFor={htmlFor}>{label}</Label>
        <FieldHint id={hintId}>{hint}</FieldHint>
      </div>
      <div className="grid max-w-md gap-2">{children}</div>
    </div>
  );
}
