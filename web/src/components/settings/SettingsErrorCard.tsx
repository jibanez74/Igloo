import {
  Card,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { cn } from "@/lib/utils";

type SettingsErrorCardProps = {
  title: string;
  message: string;
  className?: string;
};

export default function SettingsErrorCard({
  title,
  message,
  className,
}: SettingsErrorCardProps) {
  return (
    <div className={cn("max-w-5xl", className)} role="alert">
      <Card surface="error">
        <CardHeader>
          <CardTitle asChild tone="destructive">
            <h2>{title}</h2>
          </CardTitle>
          <CardDescription className="text-destructive">
            {message}
          </CardDescription>
        </CardHeader>
      </Card>
    </div>
  );
}
