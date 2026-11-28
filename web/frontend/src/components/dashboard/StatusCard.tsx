import type { ReactNode } from "react";

type StatusCardProps = {
  title: string;
  value: string;
  detail?: string;
  icon: ReactNode;
  tone?: "neutral" | "good" | "warning" | "danger";
  progress?: {
    value: number;
    label: string;
  };
  className?: string;
};

export function StatusCard({
  title,
  value,
  detail,
  icon,
  tone = "neutral",
  progress,
  className,
}: StatusCardProps) {
  const progressValue = progress
    ? Math.min(100, Math.max(0, progress.value))
    : undefined;

  return (
    <article className={`status-card status-card--${tone}${className ? ` ${className}` : ""}`}>
      <div className="status-card-topline">
        <span className="status-card-title">{title}</span>
        <span aria-hidden="true" className="status-card-icon">
          {icon}
        </span>
      </div>
      <p className="status-card-value">{value}</p>
      {detail && <p className="status-card-detail">{detail}</p>}
      {progress && (
        <div
          aria-label={progress.label}
          aria-valuemax={100}
          aria-valuemin={0}
          aria-valuenow={progressValue}
          className="status-progress"
          role="progressbar"
        >
          <span style={{ width: `${progressValue}%` }} />
        </div>
      )}
    </article>
  );
}
