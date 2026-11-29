export type LensView = "full" | "top" | "bottom";

type LensSelectorProps = {
  value: LensView;
  onChange: (lens: LensView) => void;
};

const LENS_OPTIONS: ReadonlyArray<{ value: LensView; label: string }> = [
  { value: "full", label: "Completa" },
  { value: "top", label: "Superior" },
  { value: "bottom", label: "Inferior" },
];

export function LensSelector({ value, onChange }: LensSelectorProps) {
  return (
    <div className="live-controls" role="tablist" aria-label="Enquadramento da câmera">
      {LENS_OPTIONS.map((option) => (
        <button
          key={option.value}
          aria-selected={value === option.value}
          className="live-mode-button"
          onClick={() => onChange(option.value)}
          role="tab"
          type="button"
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}
