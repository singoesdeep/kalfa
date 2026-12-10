package prompts

import "encoding/json"

// ReviewOutputSchema is REVIEW_OUTPUT_SCHEMA: the JSON Schema handed to the
// reviewer so findings come back machine-readable. It holds exactly the text
// JSON.stringify(REVIEW_OUTPUT_SCHEMA) writes, keys in source order.
//
// Strict structured output requires `required` to list EVERY key in
// `properties`; omitting a key to make it optional is rejected outright, the
// request 400s, the CLI retries it, and the review hangs until its timeout.
// So optionality is expressed as a nullable type instead, and the parser maps
// null back to absent.
//
// `claim` is a bare nullable string, with its two accepted values named in
// the review prompt instead of an `enum` here: strict structured output is
// particular about what a nullable type may carry, and the parser maps any
// value it does not recognise to "other" anyway.
//
// Treat it as read-only.
var ReviewOutputSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["findings"],"properties":{"findings":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["severity","summary","file","line","suggestion","claim"],"properties":{"severity":{"type":"string","enum":["blocker","major","minor"]},"summary":{"type":"string"},"file":{"type":["string","null"]},"line":{"type":["integer","null"]},"suggestion":{"type":["string","null"]},"claim":{"type":["string","null"]}}}}}}`)
