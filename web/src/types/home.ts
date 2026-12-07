import type { components } from "./openapi.gen";

type Schema = components["schemas"];

// Never alias an envelope: JsonSuccess.data's index signature disables
// property checking.
export type ContinueWatchingDataType = Schema["ContinueWatchingData"];

export type ContinueWatchingItemType = Schema["ContinueWatchingItem"];
export type ContinueWatchingEpisodeItemType =
  Schema["ContinueWatchingEpisodeItem"];
