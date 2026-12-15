import { useId } from "react";
import { Card, CardContent } from "@/components/ui/card";
import { Spinner } from "@/components/ui/spinner";

type SettingsLoadingCardProps = {
  label: string;
};

export default function SettingsLoadingCard({ label }: SettingsLoadingCardProps) {
  const loadingId = useId();

  return (
    <div className="max-w-5xl" role="status" aria-labelledby={loadingId}>
      <Card>
        <CardContent className="flex min-h-40 items-center justify-center">
          <div className="flex items-center gap-3 text-muted-foreground">
            <Spinner size="md" tone="primary" aria-hidden="true" />
            <span id={loadingId}>{label}</span>
          </div>
        </CardContent>
      </Card>
    </div>
  );
}
