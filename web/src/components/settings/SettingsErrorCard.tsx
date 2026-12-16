import {
  Card,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";

type SettingsErrorCardProps = {
  title: string;
  message: string;
};

export default function SettingsErrorCard({ title, message }: SettingsErrorCardProps) {
  return (
    <div className="max-w-5xl" role="alert">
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
