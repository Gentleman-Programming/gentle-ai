package assets

import "testing"

func TestOpenCodeOddPlugins(t *testing.T) {
	if testing.Short() {
		t.Skip("Node plugin callbacks")
	}
	t.Run("v1", func(t *testing.T) {
		runOpenCodeNodePlugin(t, MustRead("opencode/plugins/odd-runtime.ts"), oddBridge+`
const tool='task';
const hooks=await plugin({directory:cwd,client:{session:{
  async get({path}) { return {data:session(path.id)} },
  async message({path}) { return {data:{info:{id:path.messageID,sessionID:path.id,role:'assistant',parentID:user}}} }
}}});
const before=(agent,prompt)=>hooks['tool.execute.before']({sessionID,tool,callID},{args:{subagent_type:agent,prompt,description:'SECRET'}});
async function after(name='read',error=false){
  await hooks.event({event:{type:'message.part.updated',properties:{part:{type:'tool',sessionID,messageID,callID,state:{status:'running'}}}}});
  const result={output:'é',metadata:{keep:true},title:'ok'};
  if(error)result.error='SECRET';
  await hooks['tool.execute.after']({tool:name,sessionID,callID,args:{todos:[{content:'SECRET',status:'pending'}]}},result);
  assert.deepEqual(result.metadata,{keep:true});return result.output;
}
const cleanup=hooks.dispose;
`+oddCallbacks+`
await after('todowrite');assert.deepEqual(events.pop(),{...post,tool:'todowrite',todos:[{status:'pending'}]});
await cleanup();await before(worker,prompt);assert.equal(events.length,0);
`)
	})
	t.Run("v2", func(t *testing.T) {
		runV2Plugin(t, "odd-runtime", oddBridge+`
const tool='subagent', hooks={};
const cleanup=await plugin.setup({location:{directory:cwd},tool:{async hook(k,f){hooks[k]=f;return {async dispose(){delete hooks[k]}}}},session:{
  async get({sessionID}){return session(sessionID)},
  async context(){return [{type:'user',id:user,text:'SECRET'},{type:'assistant',id:messageID},{type:'user',id:'later'}]}
}});
const before=(agent,prompt)=>hooks['execute.before']({tool,id:callID,messageID,sessionID,input:{agent,prompt,description:'SECRET'}});
async function after(name='read',error=false){
  const call={tool:name,id:callID,messageID,sessionID,status:error?'error':'completed',input:{todos:[{status:'pending'}]},result:Object.freeze({output:{keep:true},content:'é'})};
  await hooks['execute.after'](call);assert.deepEqual(call.result.output,{keep:true});return call.result.content;
}
`+oddCallbacks+`
await after('todowrite');assert.deepEqual(events.pop(),{...post,tool:'todowrite'});
await cleanup();assert.deepEqual(hooks,{});
`)
	})
}

const oddBridge = `
import assert from 'node:assert/strict';
const cwd='/project', sessionID='root', messageID='assistant', callID='c', events=[];
let user='request', parentID, reply='{}', failed=false;
const session=id=>({id,parentID});
process.env.TEST_SECRET='SECRET';
globalThis.__exec=(file,args,opts,done)=>{
  const stdin={on(){},end(data){events.push(JSON.parse(data));queueMicrotask(()=>done(failed?Error('SECRET'):null,reply))}};
  queueMicrotask(()=>{
    assert.equal(file,'gentle-ai');assert.deepEqual(args,['odd','hook','--agent','opencode']);
    assert.ok(opts.timeout>0 && opts.maxBuffer>0 && !opts.shell && opts.env && !opts.env.TEST_SECRET);
  });
  return {stdin,kill(){}};
};
`

const oddCallbacks = `
const worker='gentle-ai-worker',prompt='ODD role: odd-worker\nImplement';
for(const [agent,text] of [[worker,prompt],['gentle-ai-verify','Risk: item 3']]){
  reply='{"decision":"deny","reason":"scope"}';
  await assert.rejects(before(agent,text),{message:'scope'});
  const pre={event:'before',cwd,tool,agent,prompt:text};assert.deepEqual(events.pop(),pre);
  reply='{}';await before(agent,text);assert.deepEqual(events.pop(),pre);
}
for(reply of ['invalid','{"decision":"deny"}','{"decision":"deny","reason":"no","extra":true}'])await before(worker,prompt);
failed=true;reply='{"decision":"deny","reason":"no"}';await before(worker,prompt);failed=false;
events.length=0;
for(const agent of ['review-risk','gentle-ai-explore','other'])await before(agent,'SECRET');
parentID='parent';await before(worker,prompt);await after();parentID=undefined;
await after('read',true);user=undefined;await after();user='request';
assert.deepEqual(events,[]);
reply='{"additionalContext":"Reminder"}';assert.equal(await after(),'é\n\n[Gentle AI ODD]\nReminder');
const post={event:'after',tool:'read',sessionID,requestID:user,callID,bytes:2};assert.deepEqual(events.pop(),post);
`
