import { useCallback, useEffect, useLayoutEffect, useRef, type KeyboardEvent } from "react";
import { Camera, Clapperboard, LayoutDashboard, LogOut, SlidersHorizontal, type LucideIcon } from "lucide-react";
import { cn } from "@/lib/utils";

export type AppView = "dashboard" | "live" | "recordings" | "cameras";

type NavigationProps = {
  selectedView: AppView;
  onViewChange: (view: AppView) => void;
  onLogout: () => void;
};

const NAV_ITEMS: { id: AppView; label: string; Icon: LucideIcon }[] = [
  { id: "dashboard", label: "Dashboard", Icon: LayoutDashboard },
  { id: "live", label: "Ao vivo", Icon: Camera },
  { id: "recordings", label: "Gravações", Icon: Clapperboard },
  { id: "cameras", label: "Câmeras", Icon: SlidersHorizontal },
];

export function Navigation({ selectedView, onViewChange, onLogout }: NavigationProps) {
  const tabListRef = useRef<HTMLDivElement>(null);
  const pillRef = useRef<HTMLSpanElement>(null);
  const tabRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const hasMounted = useRef(false);

  const movePill = useCallback(
    (animate: boolean) => {
      const pill = pillRef.current;
      const tab = tabRefs.current[NAV_ITEMS.findIndex((item) => item.id === selectedView)];
      if (!pill || !tab || !tabListRef.current) return;

      if (!animate) {
        const previousTransition = pill.style.transition;
        pill.style.transition = "none";
        pill.style.transform = `translateX(${tab.offsetLeft}px)`;
        pill.style.width = `${tab.offsetWidth}px`;
        void pill.offsetWidth;
        pill.style.transition = previousTransition;
      } else {
        pill.style.transform = `translateX(${tab.offsetLeft}px)`;
        pill.style.width = `${tab.offsetWidth}px`;
      }
    },
    [selectedView],
  );

  useLayoutEffect(() => {
    movePill(hasMounted.current);
    hasMounted.current = true;
  }, [movePill]);

  useEffect(() => {
    const updatePill = () => movePill(false);
    window.addEventListener("resize", updatePill);
    return () => window.removeEventListener("resize", updatePill);
  }, [movePill]);

  function handleKeyDown(event: KeyboardEvent<HTMLButtonElement>, currentIndex: number) {
    let nextIndex: number | undefined;
    if (event.key === "ArrowRight") nextIndex = (currentIndex + 1) % NAV_ITEMS.length;
    if (event.key === "ArrowLeft") nextIndex = (currentIndex - 1 + NAV_ITEMS.length) % NAV_ITEMS.length;
    if (event.key === "Home") nextIndex = 0;
    if (event.key === "End") nextIndex = NAV_ITEMS.length - 1;
    if (nextIndex === undefined) return;

    event.preventDefault();
    const nextItem = NAV_ITEMS[nextIndex];
    if (!nextItem) return;
    onViewChange(nextItem.id);
    tabRefs.current[nextIndex]?.focus();
  }

  return (
    <nav aria-label="Navegação principal" className="app-navigation">
      <div
        aria-label="Seções do aplicativo"
        className="t-tabs"
        ref={tabListRef}
        role="tablist"
      >
        <span aria-hidden="true" className="t-tabs-pill" ref={pillRef} />
        {NAV_ITEMS.map(({ id, label, Icon }, index) => (
          <button
            aria-controls="app-view-panel"
            aria-selected={selectedView === id}
            className={cn("t-tab", selectedView === id && "is-current")}
            id={`tab-${id}`}
            key={id}
            onClick={() => onViewChange(id)}
            onKeyDown={(event) => handleKeyDown(event, index)}
            ref={(element) => {
              tabRefs.current[index] = element;
            }}
            role="tab"
            tabIndex={selectedView === id ? 0 : -1}
            type="button"
          >
            <Icon aria-hidden="true" size={15} strokeWidth={1.8} />
            <span>{label}</span>
          </button>
        ))}
      </div>
      <button className="logout-button" onClick={onLogout} type="button">
        <LogOut aria-hidden="true" size={15} strokeWidth={1.8} />
        <span>Sair</span>
      </button>
    </nav>
  );
}
