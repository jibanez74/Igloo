// Pure data: compiled under both tsconfig.app.json and tsconfig.node.json.

export const BRAND_MARK_VIEWBOX = "0 0 64 64";

export const BRAND_MARK_GLYPH_VIEWBOX = "10 21 44 24";

/**
 * The seams are non-overlapping `evenodd` holes, 4 units wide so they hold a
 * pixel at 16 px, so the path reads on any background.
 */
export const BRAND_MARK_PATH = [
  // Dome + ground course, with the doorway (x 26.5–37.5, apex y 35) on the base edge.
  "M10 45V43a22 22 0 0 1 44 0v2H37.5V40.5a5.5 5.5 0 0 0-11 0V45Z",
  // Horizontal course seam (y 31–35). Its ends run along the dome's own arc:
  // straight ends would leave a sliver of dome outside the cut.
  "M11.506 35H52.494A22 22 0 0 0 50.439 31H13.561A22 22 0 0 0 11.506 35Z",
  // Bottom course joints, stopping short of the ground.
  "M16.5 35V42.5H19.5V35Z",
  "M44.5 35V42.5H47.5V35Z",
  // Top course joints, staggered between the ones below.
  "M23.5 31V25H26.5V31Z",
  "M37.5 31V25H40.5V31Z",
].join("");
