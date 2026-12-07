import { useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  DndContext,
  closestCenter,
  KeyboardSensor,
  PointerSensor,
  TouchSensor,
  useSensor,
  useSensors,
  DragOverlay,
  defaultScreenReaderInstructions,
} from "@dnd-kit/core";
import type { DragEndEvent, DragStartEvent, UniqueIdentifier } from "@dnd-kit/core";
import {
  SortableContext,
  sortableKeyboardCoordinates,
  verticalListSortingStrategy,
  arrayMove,
} from "@dnd-kit/sortable";
import { restrictToVerticalAxis } from "@dnd-kit/modifiers";
import SortableTrackItem from "./SortableTrackItem";
import TrackItem from "./TrackItem";
import { trackRowProps } from "@/lib/track-row-props";
import { useTrackPlaybackMatcher } from "@/hooks/useTrackPlaybackMatcher";
import { useShortcutHints } from "@/hooks/useShortcutHints";
import type { PlaylistTrackType } from "@/types/music";

type DraggableTrackListProps = {
  tracks: PlaylistTrackType[];
  canEdit: boolean;
  onReorder: (trackIds: number[]) => void;
  onPlayTrack: (track: PlaylistTrackType) => void;
  onRemoveTrack: (trackId: number) => void;
};

export default function DraggableTrackList({
  tracks,
  canEdit,
  onReorder,
  onPlayTrack,
  onRemoveTrack,
}: DraggableTrackListProps) {
  const matchTrackPlayback = useTrackPlaybackMatcher();
  const { showShortcutHints } = useShortcutHints();
  const [activeId, setActiveId] = useState<UniqueIdentifier | null>(null);
  // dnd-kit's announcements see only the active item.
  const keyboardDragRef = useRef(false);
  // A drag starts over its own slot; that self-over is news only once it left.
  const hasLeftOriginRef = useRef(false);

  const sensors = useSensors(
    useSensor(PointerSensor, {
      activationConstraint: {
        distance: 8,
      },
    }),
    useSensor(TouchSensor, {
      activationConstraint: {
        delay: 200,
        tolerance: 5,
      },
    }),
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    })
  );

  const handleDragStart = (event: DragStartEvent) => {
    keyboardDragRef.current = event.activatorEvent instanceof KeyboardEvent;
    hasLeftOriginRef.current = false;
    setActiveId(event.active.id);
  };

  const handleDragEnd = (event: DragEndEvent) => {
    const { active, over } = event;
    setActiveId(null);

    if (over && active.id !== over.id) {
      const oldIndex = tracks.findIndex((t) => t.id === active.id);
      const newIndex = tracks.findIndex((t) => t.id === over.id);

      if (oldIndex !== -1 && newIndex !== -1) {
        const newOrder = arrayMove(tracks, oldIndex, newIndex);
        onReorder(newOrder.map((t) => t.id));
      }
    }
  };

  const handleDragCancel = () => {
    setActiveId(null);
  };

  const activeTrack = activeId
    ? tracks.find((t) => t.id === activeId)
    : null;

  const sortableIds = tracks.map((t) => t.id);

  // A touch-first device has no space bar: it gets the hold-and-drag gesture.
  const screenReaderInstructions = showShortcutHints
    ? defaultScreenReaderInstructions
    : { draggable: "Touch and hold a track, then drag it to a new position." };

  const announcements = {
    onDragStart({ active }: Pick<DragStartEvent, "active">) {
      const track = tracks.find((t) => t.id === active.id);
      const pickedUp = `Picked up ${track?.title || "track"}.`;
      return keyboardDragRef.current
        ? `${pickedUp} Press space to drop, or escape to cancel.`
        : pickedUp;
    },
    onDragOver({ active, over }: { active: { id: UniqueIdentifier }; over: { id: UniqueIdentifier } | null }) {
      if (!over) return;
      const activeTrack = tracks.find((t) => t.id === active.id);
      if (over.id === active.id) {
        // Would replace the pick-up message in the live region before it is
        // read.
        if (!hasLeftOriginRef.current) return;
        return `${activeTrack?.title || "Track"} is back in its original position`;
      }
      hasLeftOriginRef.current = true;
      const overTrack = tracks.find((t) => t.id === over.id);
      if (activeTrack && overTrack) {
        return `${activeTrack.title} is over ${overTrack.title}`;
      }
    },
    onDragEnd({ active, over }: DragEndEvent) {
      const activeTrack = tracks.find((t) => t.id === active.id);
      if (over && active.id !== over.id) {
        const oldIndex = tracks.findIndex((t) => t.id === active.id);
        const newIndex = tracks.findIndex((t) => t.id === over.id);
        if (activeTrack && newIndex !== -1) {
          const side = newIndex > oldIndex ? "after" : "before";
          return `${activeTrack.title} was moved ${side} ${tracks[newIndex].title}`;
        }
      }
      return `${activeTrack?.title || "Track"} was dropped`;
    },
    onDragCancel({ active }: { active: { id: UniqueIdentifier } }) {
      const track = tracks.find((t) => t.id === active.id);
      return `Dragging cancelled. ${track?.title || "Track"} was returned to its original position.`;
    },
  };

  return (
    <div className="overflow-hidden rounded-xl border border-primary/10 bg-muted/30">
      <DndContext
        sensors={sensors}
        collisionDetection={closestCenter}
        onDragStart={handleDragStart}
        onDragEnd={handleDragEnd}
        onDragCancel={handleDragCancel}
        modifiers={[restrictToVerticalAxis]}
        accessibility={{
          announcements,
          screenReaderInstructions,
        }}
      >
        <SortableContext
          items={sortableIds}
          strategy={verticalListSortingStrategy}
        >
          <div className="divide-y divide-border/30">
            {tracks.map((track) => (
              <SortableTrackItem
                key={track.id}
                sortableId={track.id}
                {...trackRowProps(track)}
                variant="playlist"
                {...matchTrackPlayback(track.id)}
                onPlay={() => onPlayTrack(track)}
                showActionsMenu
                canRemoveFromPlaylist={canEdit}
                onRemoveFromPlaylist={() => onRemoveTrack(track.id)}
              />
            ))}
          </div>
        </SortableContext>

        {/* Under body: the page's enter transform would make an ancestor
           the fixed overlay's containing block and shift it (and the drop
           target). */}
        {createPortal(
          <DragOverlay>
            {activeTrack ? (
              <div className="rounded-lg bg-card shadow-2xl ring-2 ring-ring">
                <TrackItem
                  {...trackRowProps(activeTrack)}
                  variant="playlist"
                  isPlaying={false}
                  isCurrentTrack={false}
                  onPlay={() => {}}
                  isDraggable
                  isDragging
                />
              </div>
            ) : null}
          </DragOverlay>,
          document.body,
        )}
      </DndContext>
    </div>
  );
}
