// Unit tests for who moves the check graph's view (traceplayer.js).
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ViewOwner } from '../static/js/traceplayer.js';

const state = (o) => ({ framing: o.framing, following: o.following });

test('the trace frames and follows until someone takes the view', () => {
  const o = new ViewOwner();
  assert.deepEqual(state(o), { framing: true, following: true });
  o.resume(); // the replay on load keeps the trace's framing
  assert.deepEqual(state(o), { framing: true, following: true });
});

test('stepping hands the view to the replay: followed, not framed', () => {
  const o = new ViewOwner();
  o.replay();
  assert.deepEqual(state(o), { framing: false, following: true });
});

test('the person stops both, until play or a step resumes following', () => {
  const o = new ViewOwner();
  o.person();
  assert.deepEqual(state(o), { framing: false, following: false });
  o.resume();
  assert.deepEqual(state(o), { framing: false, following: true });
  o.person();
  o.replay();
  assert.deepEqual(state(o), { framing: false, following: true });
});
