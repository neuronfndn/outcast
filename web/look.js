// Makes the code viewer sit on the page's own background, not its theme's.
export const pageBackground = `:host, pre, [data-code] {
  --diffs-light-bg: #fff !important;
  --diffs-dark-bg: #141414 !important;
  --diffs-gap-block: 0px;
}`;
