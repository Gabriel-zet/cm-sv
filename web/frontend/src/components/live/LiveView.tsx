import { useEffect, useRef, useState } from "react";
import { getLiveMjpegUrl } from "@/lib/api";

type LiveViewProps = {
  active: boolean;
};

export function LiveView({ active }: LiveViewProps) {
  const imageRef = useRef<HTMLImageElement>(null);
  const [streamError, setStreamError] = useState(false);

  useEffect(() => {
    const image = imageRef.current;
    if (!active || !image) return;

    setStreamError(false);
    image.src = getLiveMjpegUrl();
    return () => {
      image.removeAttribute("src");
    };
  }, [active]);

  return (
    <div className="live-view">
      <div className="live-viewport">
        <img
          alt="Transmissão ao vivo"
          className="live-image"
          data-testid="live-player"
          hidden={!active || streamError}
          onError={() => {
            if (active) setStreamError(true);
          }}
          ref={imageRef}
        />
        {(!active || streamError) && (
          <p aria-live="polite" className="live-inactive-message" role={streamError ? "status" : undefined}>
            {streamError
              ? "Não foi possível conectar à transmissão ao vivo."
              : "A transmissão será iniciada ao abrir esta visualização."}
          </p>
        )}
      </div>
      <p className="live-caption">Transmissão MJPEG local</p>
    </div>
  );
}
