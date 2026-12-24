import { stationsApi, type StationListQuery } from "../api.js";
import { readAllPages } from "./readAllPages.js";

// Every station of the query, over all pages.
export const listAllStations = (query: Omit<StationListQuery, "limit" | "continue">, signal: AbortSignal) =>
  readAllPages((pageToken) => stationsApi.list({ ...query, limit: "200", continue: pageToken }, signal));
