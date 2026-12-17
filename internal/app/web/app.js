const PAGES=[['home','Control'],['cam','Camera'],['manual','Manual'],['map','Map'],['lidar','Lidar'],['sched','Schedules'],['set','Settings'],['opts','Options'],['bus','Bus']];
const nav=document.getElementById('nav');
let current='home';
function show(id){
  // Leaving a page while a direction is held has to stop the robot. The blur
  // and visibilitychange handlers only catch losing the whole tab, and both
  // D-pads live on pages you can navigate away from mid-press.
  if(typeof driveRelease==='function') driveRelease();
  current=id;
  PAGES.forEach(([k])=>document.getElementById('p-'+k).hidden = k!==id);
  [...nav.children].forEach(b=>b.className = b.dataset.k===id?'on':'');
  if(typeof manualPage==='function') manualPage(id==='manual');
  if(id==='cam') camTick();
  if(id==='map') loadMap();
  if(id==='sched') loadSchedules();
  if(id==='lidar') loadLidar();
  if(id==='set'){ loadSettings(); loadRoomSettings(); loadClock(); }
  if(id==='opts'){ loadDnd(); loadDust(); loadWash(); loadDry(); loadPeak();
                   loadVolume(); loadUni(); loadConsumables(); }
  busPage(id==='bus');
}
PAGES.forEach(([k,label])=>{
  const b=document.createElement('button');
  b.textContent=label; b.dataset.k=k; b.className=k==='home'?'on':'';
  b.onclick=()=>show(k); nav.appendChild(b);
});

const BTNS = __BTNS__;
const btnWrap = document.getElementById('btns');
BTNS.forEach((b,i)=>{
  const el=document.createElement('button');
  el.className=(b.move?'move ':'')+(i===0?'full':'');
  // the bus tag is not decoration: an mqtt button fails while only the local
  // path is up, and the error says so, but the tag says so before the tap.
  el.innerHTML=b.label+(b.move?' <span class="tag">moves</span>':'')
    +(b.bus!=='bus'?' <span class="tag mq">'+b.bus+'</span>':'')
    +(b.untested?' <span class="tag untested">untested</span>':'');
  el.onclick=()=>send(b.cmd,el);
  btnWrap.appendChild(el);
});
function toast(msg,cls){const t=document.getElementById('toast');t.textContent=msg;
  t.className='show '+(cls||'');setTimeout(()=>t.className=t.className.replace('show',''),2600);}
async function send(cmd,el){
  el.disabled=true;
  try{const r=await fetch('/api/command',{method:'POST',headers:{'Content-Type':'application/json'},
        body:JSON.stringify({cmd})});
      const j=await r.json();
      // 9668 stopped acking after the 2026-07-26 re-pair but still obeyed, so a
      // missing ack is "sent", not a failure. Only an explicit reject is red.
      if(j.ok&&j.ack==='OK') toast(cmd+': OK','ok');
      else if(j.ok) toast(cmd+' via '+(j.bus||'?'),'ok');
      else toast(cmd+': '+(j.text||j.error||j.reply||'rejected'),'bad');
  }catch(e){toast(cmd+': '+e,'bad');}
  el.disabled=false;
  setTimeout(refresh,1500); // the 15 s poll would show the new state late
}
function set(id,v){const e=document.getElementById(id); if(e) e.textContent=v||'-';}
// A post-command refresh and the 15 s poll can be in flight at once. A response
// paints only if it is newer than the last one that painted, so a stale
// response finishing late cannot put pre-command state back on screen, and a
// slow but newest response still lands (the panel never freezes).
let refreshSeq=0, paintedSeq=0;
async function refresh(){
  const myseq=++refreshSeq;
  try{const j=await (await fetch('/api/status')).json();
     if(myseq<paintedSeq) return; paintedSeq=myseq;
     set('s-sn', j.device_sn); set('s-host', j.host);
     const bd=j.battery_detail;
     let bat = j.battery>=0 ? j.battery+'%' : '-';
     if(bd&&bd.valid){
       // charge_state 1 is a charge in progress, 2 is on the dock with the pack
       // full. Both mean docked; only one of them means current is flowing.
       if(bd.charge_state===1) bat += ' \u00b7 charging';
       else if(bd.charge_state>0) bat += ' \u00b7 on dock';
     } else if(j.battery_source==='mqtt') bat += ' (dp)';
     set('s-bat', bat);
     // A state derived from the charge state disagrees with the last report,
     // and which one is on screen is worth saying out loud.
     set('s-state', j.work_status
       + (j.work_status_source==='charge'
          ? ' \u00b7 from charge state, last report said ' + (j.work_status_reported||'nothing')
          : ''));
     const lo=j.local||{};
     document.getElementById('ldot').classList.toggle('on', !!(lo.battery&&lo.battery.valid));
     set('s-local', !lo.available ? 'off-device'
       : (lo.battery&&lo.battery.valid ? 'chassis bus live' : (lo.last_error||'waiting')));
     // The robot's own cloud link, not ours. Ours is normally off and saying so
     // told nobody anything; this is the one that matters, because it is how the
     // robot gets its clock.
     const rc=j.robot_cloud, m=j.mqtt||{};
     document.getElementById('mdot').classList.toggle('on', rc===2);
     let cl = rc===undefined ? 'unknown' : (rc===2?'connected':'state '+rc);
     if(m.mode&&m.mode!=='off') cl+=' \u00b7 x10-ctl '+(m.connected?'joined':'joining');
     set('s-mqtt', cl);
     if(j.ok){document.getElementById('dot').classList.add('on');
       set('s-name', (j.robot&&j.robot.name)||'online');
       set('s-model', (j.robot&&j.robot.model));}
     else{document.getElementById('dot').classList.remove('on');
       set('s-name', j.error||'unreachable');}
  }catch(e){
    if(myseq<paintedSeq) return; paintedSeq=myseq;
    // x10-ctl itself is gone: nothing below is live any more.
    set('s-name','unreachable');
    ['s-bat','s-state','s-local','s-mqtt'].forEach(id=>set(id,'-'));
    ['dot','ldot','mdot'].forEach(id=>document.getElementById(id).classList.remove('on'));
  }
}

// --- camera. Polled at 2 fps only while its page is open, so a phone left on
// the map page is not quietly encoding JPEGs on the robot's CPU.
const camImg=document.getElementById('cam'), camLive=document.getElementById('camLive');
let camTimer=null;
function camShot(){
  camImg.src='/api/camera.jpg?scale=3&q=70&t='+Date.now();
  fetch('/api/camera').then(r=>r.json()).then(m=>{
    if(!m.available){ set('camAge', m.error||'no segment'); return; }
    const a=m.age_seconds;
    set('camAge', a==null ? m.width+'x'+m.height
      : (a<5 ? 'live \u00b7 '+m.width+'x'+m.height
             : 'STALE \u00b7 '+(a<120? a+' s' : Math.floor(a/60)+' min')+' old'));
  }).catch(()=>{});
}
// The repeat used to be started only by the checkbox's onchange handler, which
// never fires when the box is checked in the markup - so the page took one
// frame and then sat there until you toggled it off and on. Same shape of bug
// as the lidar's, and the same fix: one function, called on load and on every
// page switch as well as on change.
function camTick(){
  clearInterval(camTimer); camTimer=null;
  if(!camLive.checked) return;
  camShot();
  camTimer=setInterval(()=>{ if(current==='cam') camShot(); },500);
}
camLive.onchange=camTick;
camTick();

// Supplement LED. The channel takes a 0..100 level and the robot accepts one -
// it logs CtrlLight level=60, enable=1 - but the LED itself does not dim,
// checked by eye. So this is a switch, and the level is only ever 0 or 100.
const camLight=document.getElementById('camLight');
camLight.onchange=()=>{
  fetch('/api/camera/light?level='+(camLight.checked?100:0),{method:'POST'})
    .then(r=>r.json())
    .then(j=>{ if(!j.ok) toast(j.error||'light failed'); })
    .catch(()=>toast('light error'));
};

// --- map
// Layers come from /api/map, which reports each one's own frame. Cliff is
// 172x229 and coverage 174x232 against the map's 266x336, so the dock, the
// robot and every zone are map-frame only.
let mapLoaded=false, mapLayer='house', mapLayerMain=true;
function drawMap(){
  document.getElementById('map').src='/api/map.png?layer='+mapLayer+'&flip='+mapFlipMode+'&t='+Date.now();
  drawOverlay();
}

// Overlay: the dock and the robot's trail, in map pixels on top of the PNG.
//
// This is the test for the coordinate transform and it needs no driving. The
// dock's world position is known from dock_pose.yaml, so if the marker lands on
// the dock in the image, world-to-pixel is right. If it lands somewhere else,
// the flip applied to the PNG and the transform disagree - which is the thing
// most likely to be wrong, since the map is rendered mirrored.
function drawOverlay(){
  const svg=document.getElementById('mapOv');
  if(!document.getElementById('mapOverlay').checked){ svg.innerHTML=''; set('mapDock','overlay off'); return; }
  // Cliff and coverage have their own size and origin. Drawing map-frame
  // pixels on them puts the dock in the wrong room, so draw nothing and say so.
  if(!mapLayerMain){ svg.innerHTML=''; set('mapDock','this layer has its own frame');
                     set('mapZones','map frame only'); return; }
  fetch('/api/pose').then(r=>r.json()).then(j=>{
    if(!j.ok){ svg.innerHTML=''; set('mapDock', j.error||'unavailable'); return; }
    const f=j.frame, W=f.width, H=f.height;
    svg.setAttribute('viewBox','0 0 '+W+' '+H);
    // The PNG is served flipped; the coordinates are not. Mirror x to match.
    const fx = (mapFlipMode==='h'||mapFlipMode==='both') ? (x=>W-x) : (x=>x);
    const fy = (mapFlipMode==='v'||mapFlipMode==='both') ? (y=>H-y) : (y=>y);
    // No path. The 0x92d203d6 records are not the pixel tuples they look like -
    // most fall outside the map and the few that do not draw somewhere wrong.
    // Drawing a dozen mystery points is worse than drawing none, so the trail
    // stays off until the format is actually understood.
    let g='';
    // Keep-out geometry, in world metres, through the same transform the dock
    // marker validated.
    zoneFrame=f;
    const build=zones=>{
      let zg='';
      zones.forEach(zn=>{
        const pts=zn.points.map(p=>{
          const px=(p.x-f.origin_x)/f.resolution, py=(p.y-f.origin_y)/f.resolution;
          return fx(px).toFixed(1)+','+fy(py).toFixed(1);
        }).join(' ');
        if(zn.kind==='wall')
          zg+='<polyline points="'+pts+'" fill="none" stroke="#ff5c5c" stroke-width="2"/>';
        else
          zg+='<polygon points="'+pts+'" fill="'+(zn.kind==='nomop'?'#4c9fff':'#ff5c5c')
             +'" fill-opacity="0.25" stroke="'+(zn.kind==='nomop'?'#4c9fff':'#ff5c5c')
             +'" stroke-width="1.2"/>';
      });
      set('mapZones', (zones.length ? zones.length+' zone(s)' : 'none')
        +(zoneDraft?' \u00b7 unsaved':''));
      return zg;
    };
    // The robot, but only when the pose is in the map frame.
    if(j.pose_px){
      g+='<circle cx="'+fx(j.pose_px.x).toFixed(1)+'" cy="'+fy(j.pose_px.y).toFixed(1)
        +'" r="4.5" fill="#ff8c42" stroke="#000" stroke-width="0.7"/>';
    }
    if(j.dock){
      g+='<circle cx="'+fx(j.dock.px).toFixed(1)+'" cy="'+fy(j.dock.py).toFixed(1)
        +'" r="4" fill="none" stroke="#5ad68a" stroke-width="1.6"/>';
      set('mapDock','pixel '+j.dock.px.toFixed(0)+', '+j.dock.py.toFixed(0)
        +(j.pose ? ' \u00b7 robot '+j.pose.frame+' frame' : ''));
    }
    // One assignment, at the end, with the zones already in it. Two of them was
    // the bug: zones went in first and the second assignment wiped them, so a
    // freshly drawn zone was reported saved and never appeared.
    const paint=zg=>{ svg.innerHTML=zg+g; };
    // While editing, draw the working copy - otherwise a redraw would silently
    // discard zones the user has added but not yet saved.
    if(zoneDraft&&zoneList) paint(build(zoneList));
    else {
      paint('');
      fetch('/api/zones').then(r=>r.json()).then(z=>{
        if(z.ok&&z.zones){ zoneList=z.zones; paint(build(z.zones)); }
      }).catch(()=>{});
    }
  }).catch(()=>set('mapDock','error'));
}
document.getElementById('mapOverlay').onchange=drawOverlay;
zoneMapEvents();
// room palette must match roomColours in view.go so the list reads as a legend
const ROOM_RGB=['#0000','#4c9fff','#ff8c42','#5ad68a','#e06cd8','#f2d04b','#6be0d8','#b080ff','#a0a8b4'];
let roomsLoaded=false;
// Cleaning order is the order rooms were ticked, not the order they happen to
// sit in the list. The encoder has always sent an explicit per-room order -
// SelectRoomsClean carries Room{id, order} - but this page collected the ticks
// with querySelectorAll(':checked'), which returns DOM order, so whatever the
// user clicked first was thrown away before it reached the request.
let roomPick=[];
function roomOrderPaint(){
  const names={};
  document.querySelectorAll('#roomList .room').forEach(d=>{
    const id=+d.querySelector('input').value;
    names[id]=d.dataset.name||('room '+id);
    d.querySelector('.ord').textContent = roomPick.indexOf(id)<0 ? '' : (roomPick.indexOf(id)+1);
  });
  set('roomOrder', roomPick.length ? roomPick.map((id,i)=>(i+1)+'. '+names[id]).join('  \u00b7  ')
                                   : 'none picked');
}
function roomToggle(id,on){
  roomPick=roomPick.filter(x=>x!==id);
  if(on) roomPick.push(id);
  roomOrderPaint();
}
function loadRooms(){
  if(roomsLoaded) return;
  fetch('/api/rooms').then(r=>r.ok?r.json():Promise.reject()).then(j=>{
    roomsLoaded=true;
    roomPick=[];
    set('roomInfo', (j.map_name||'map')+' \u00b7 #'+j.map_id);
    const list=document.getElementById('roomList'); list.innerHTML='';
    j.rooms.forEach(rm=>{
      const d=document.createElement('label'); d.className='room'; d.dataset.name=rm.name;
      d.innerHTML='<span class="ord"></span><input type="checkbox" value="'+rm.id+'">'
        +'<span class="swatch" style="background:'+(ROOM_RGB[rm.id]||'#888')+'"></span>'
        +'<span class="rid">'+rm.id+'</span><span>'+rm.name+'</span>';
      d.querySelector('input').onchange=ev=>roomToggle(rm.id, ev.target.checked);
      list.appendChild(d);
    });
    roomOrderPaint();
  }).catch(()=>set('roomInfo','unavailable'));
}
document.getElementById('roomGo').onclick=async(e)=>{
  const ids=roomPick.slice();
  if(!ids.length){ toast('pick at least one room','bad'); return; }
  e.target.disabled=true;
  try{
    const r=await fetch('/api/roomclean',{method:'POST',headers:{'Content-Type':'application/json'},
      body:JSON.stringify({rooms:ids})});
    const j=await r.json();
    toast(j.ok?('cleaning '+ids.length+' room(s) via '+j.bus):(j.error||'rejected'), j.ok?'ok':'bad');
  }catch(err){ toast(''+err,'bad'); }
  e.target.disabled=false;
};

function loadMap(){
  loadRooms();
  if(mapLoaded){ drawMap(); return; }
  fetch('/api/map').then(r=>r.ok?r.json():Promise.reject()).then(doc=>{
    mapLoaded=true;
    const md=doc.metaData||{}, m=md.x10Frame||{};
    set('mapMeta','#'+md.vendorMapId+' \u00b7 '+m.width+'x'+m.height+' \u00b7 '+m.resolution_m_per_px.toFixed(3)+' m/px');
    const wrap=document.getElementById('mapTabs'); wrap.innerHTML='';
    (md.x10Layers||[]).forEach((L,i)=>{
      const b=document.createElement('button');
      b.textContent=L.label; b.className=i===0?'on':'';
      b.title=(L.width&&L.height?L.width+'x'+L.height:'')+(L.main_frame?'':' · own frame');
      b.onclick=()=>{ [...wrap.children].forEach(c=>c.className=''); b.className='on';
                      mapLayer=L.key; mapLayerMain=L.main_frame!==false; drawMap(); drawOverlay(); };
      wrap.appendChild(b);
      if(i===0){ mapLayer=L.key; mapLayerMain=L.main_frame!==false; }
    });
    drawMap();
  }).catch(()=>set('mapMeta','no map on disk'));
}

// --- schedules
const DAYS=['Sun','Mon','Tue','Wed','Thu','Fri','Sat'];
// schToast shows an edit reply: the error, else any warning, else label.
function schToast(j,label){
  const warn=[j.warning,j.readback_error].filter(Boolean).join('. ');
  if(!j.ok) toast(j.error||'failed','bad');
  else if(warn) toast(warn,'bad');
  else toast(label);
}
function schAction(body,label){
  fetch('/api/schedule',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify(body)})
    .then(r=>r.json())
    .then(j=>{ schToast(j,label); loadSchedules(); })
    .catch(()=>toast('error'));
}
// Room names and the room list both live on the settings payload, and the room
// picker cannot be drawn without them, so this waits rather than racing.
function loadSchedules(){
  const ready = roomSetView ? Promise.resolve()
    : fetch('/api/roomsettings').then(r=>r.json())
        .then(j=>{ if(j.ok){ roomSetView=j.view; drawSnRooms(); } }).catch(()=>{});
  ready.then(drawSchedules);
}
function drawSchedules(){
  fetch('/api/schedules').then(r=>r.ok?r.json():Promise.reject()).then(j=>{
    const list=document.getElementById('schList'); list.innerHTML='';
    const all=j.schedules||[];
    set('schCount', all.length+' configured');
    const warn=document.getElementById('schWarn');
    warn.textContent=j.warning||''; warn.hidden=!j.warning;
    drawNewSchedule(j.names||{});
    all.forEach(s=>{
      const d=document.createElement('div'); d.className='sched';
      const days=(s.days&&s.days.length)?s.days.join(' '):'once';
      // Room ids mean nothing on their own; the names come from the map, which
      // the settings page already loads.
      const rn=(s.rooms||[]).map(id=>{
        const r=(roomSetView&&roomSetView.rooms||[]).find(x=>x.id===id);
        return r?r.name:('#'+id);
      });
      d.innerHTML='<div class="st">'+s.at+'</div><div class="sd">'+days+'</div>'
        +'<div class="sx"><button data-id="'+s.id+'" data-ct="'+(s.create_time||0)+'" data-act="'
        +(s.enabled?'disable':'enable')+'">'+(s.enabled?'on':'off')+'</button>'
        +' <button data-edit="'+s.id+'">edit</button></div>';
      if(!s.enabled) d.classList.add('off');
      list.appendChild(d);

      // Editor, hidden until asked for. week_bits is a Sunday-first bitmask -
      // bit 0 Sunday - which matches the two schedules already on the robot
      // (18 = Mon+Thu, 36 = Tue+Fri).
      const ed=document.createElement('div');
      ed.className='card'; ed.style.margin='6px 0'; ed.style.padding='8px 10px'; ed.hidden=true;
      ed.innerHTML='<div class="row"><span class="k">Time</span><span class="v">'
        +'<input type="time" id="st'+s.id+'" value="'+s.at+'"></span></div>'
        +'<div class="row"><span class="k">Days</span><span class="v">'
        +DAYS.map((n,i)=>'<label class="lbl" style="margin-left:6px"><input type="checkbox" '
          +'class="dow'+s.id+'" value="'+i+'"'+((s.week_bits>>i)&1?' checked':'')+'> '+n+'</label>').join('')
        +'</span></div>'
        +'<div class="row"><span class="k">Rooms</span><span class="v" id="rmc'+s.id+'">-</span></div>'
        +'<div class="note">Tick to add. The number is the cleaning order, and the '
        +'arrows change it. The robot cleans them in the order shown.</div>'
        +'<div id="rml'+s.id+'"></div>'
        +'<div class="grid" style="margin-top:8px"><button data-rooms="'+s.id+'">Save rooms</button></div>'
        +'<div class="grid" style="margin-top:8px"><button data-save="'+s.id+'">Save time</button>'
        +'<button data-del="'+s.id+'">Delete</button></div>';
      list.appendChild(ed);
      d.querySelector('[data-edit]').onclick=()=>{ ed.hidden=!ed.hidden; };

      ed.querySelector('[data-save]').onclick=()=>{
        const t=document.getElementById('st'+s.id).value.split(':');
        let bits=0;
        ed.querySelectorAll('.dow'+s.id+':checked').forEach(c=>{ bits|=1<<(+c.value); });
        schAction({id:s.id,create_time:s.create_time,action:'retime',hour:+t[0],minute:+t[1],week_bits:bits},'time saved');
      };
      // Order is the whole point: the robot cleans in the order the list is
      // sent, so the picked array IS the setting and the ticks only edit it.
      const picked=[...(s.rooms||[])];
      const roomName=id=>{
        const r=(roomSetView&&roomSetView.rooms||[]).find(x=>x.id===id);
        return r?r.name:('#'+id);
      };
      const drawRooms=()=>{
        const box=ed.querySelector('#rml'+s.id); if(!box) return;
        const all=(roomSetView&&roomSetView.rooms||[]);
        set('rmc'+s.id, picked.length ? picked.length+' selected'
                                      : 'none - this schedule would clean nothing');
        let h='';
        picked.forEach((id,i)=>{
          h+='<div class="room"><input type="checkbox" data-drop="'+id+'" checked>'
            +'<span class="swatch" style="background:'+(ROOM_RGB[id]||'#888')+'"></span>'
            +'<span class="rid">'+(i+1)+'</span><span style="flex:1">'+roomName(id)+'</span>'
            +'<button data-up="'+id+'"'+(i===0?' disabled':'')+'>↑</button>'
            +'<button data-down="'+id+'"'+(i===picked.length-1?' disabled':'')+'>↓</button></div>';
        });
        all.filter(r=>picked.indexOf(r.id)<0).forEach(r=>{
          h+='<div class="room" style="opacity:.65"><input type="checkbox" data-add="'+r.id+'">'
            +'<span class="swatch" style="background:'+(ROOM_RGB[r.id]||'#888')+'"></span>'
            +'<span class="rid">-</span><span style="flex:1">'+r.name+'</span></div>';
        });
        box.innerHTML=h || '<div class="note">No rooms on the map yet.</div>';
        box.querySelectorAll('[data-add]').forEach(c=>{
          c.onchange=()=>{ picked.push(+c.dataset.add); drawRooms(); };
        });
        box.querySelectorAll('[data-drop]').forEach(c=>{
          c.onchange=()=>{ const i=picked.indexOf(+c.dataset.drop);
                           if(i>=0) picked.splice(i,1); drawRooms(); };
        });
        const swap=(i,j)=>{ const t=picked[i]; picked[i]=picked[j]; picked[j]=t; drawRooms(); };
        box.querySelectorAll('[data-up]').forEach(b=>{
          b.onclick=()=>{ const i=picked.indexOf(+b.dataset.up); if(i>0) swap(i,i-1); };
        });
        box.querySelectorAll('[data-down]').forEach(b=>{
          b.onclick=()=>{ const i=picked.indexOf(+b.dataset.down);
                          if(i>=0&&i<picked.length-1) swap(i,i+1); };
        });
      };
      drawRooms();
      ed.querySelector('[data-rooms]').onclick=()=>{
        if(!picked.length){ toast('pick at least one room','bad'); return; }
        fetch('/api/schedulerooms',{method:'POST',headers:{'Content-Type':'application/json'},
          body:JSON.stringify({id:s.id,create_time:s.create_time,rooms:picked.map(id=>({id:id}))})})
          .then(r=>r.json())
          .then(j=>{ schToast(j,'rooms saved, cleaning order '+picked.join(' → '));
                     loadSchedules(); })
          .catch(()=>toast('error'));
      };
      ed.querySelector('[data-del]').onclick=()=>{
        if(confirm('Delete schedule '+s.id+' ('+s.at+')?'))
          schAction({id:s.id,create_time:s.create_time,action:'delete'},'deleted');
      };

      // Without a create_time the record cannot be named, so an edit could land
      // on a slot that was replaced since the list loaded. Turn editing off for
      // that record and say why rather than send an unguarded change.
      if(!s.create_time){
        [...d.querySelectorAll('button'), ...ed.querySelectorAll('button')]
          .forEach(b=>{ b.disabled=true; });
        const n=document.createElement('div'); n.className='note';
        n.textContent='No create_time from the robot for this schedule, so editing is off to avoid touching a slot that was replaced. Reboot the robot or recreate it.';
        d.appendChild(n);
      }
    });
    list.querySelectorAll('button[data-id]').forEach(b=>{
      b.onclick=()=>{
        b.disabled=true;
        fetch('/api/schedule',{method:'POST',headers:{'Content-Type':'application/json'},
          body:JSON.stringify({id:+b.dataset.id,create_time:+b.dataset.ct,action:b.dataset.act})})
          .then(r=>r.json()).then(j=>{
            schToast(j,'schedule '+b.dataset.id+' '+b.dataset.act+'d');
            loadSchedules();
          }).catch(()=>{ toast('error'); b.disabled=false; });
      };
    });
  }).catch(()=>set('schCount','unavailable'));
}

// The add form is drawn once; redrawing on every list refresh would drop what
// the user has ticked so far.
let snDrawn=false;
const esc=t=>String(t).replace(/[&<>"']/g,c=>'&#'+c.charCodeAt(0)+';');
// Rooms follow the map: kept rooms keep their tick, new rooms start ticked.
function drawSnRooms(){
  const box=document.getElementById('snRooms'); if(!box) return;
  const rooms=(roomSetView&&roomSetView.rooms)||[];
  set('snState',rooms.length?'':'no rooms on the map');
  const was={};
  box.querySelectorAll('.snroom').forEach(c=>{ was[c.value]=c.checked; });
  box.innerHTML=rooms.map(r=>
    '<label class="room"><input type="checkbox" class="snroom" value="'+r.id+'"'
    +((was[r.id]===undefined||was[r.id])?' checked':'')+'>'
    +'<span class="swatch" style="background:'+(ROOM_RGB[r.id]||'#888')+'"></span>'
    +'<span style="flex:1">'+esc(r.name)+'</span></label>').join('');
}
function drawNewSchedule(names){
  drawSnRooms();
  if(snDrawn||!((roomSetView&&roomSetView.rooms)||[]).length) return;
  snDrawn=true;
  document.getElementById('snDays').innerHTML=DAYS.map((n,i)=>
    '<label class="lbl" style="margin-left:6px"><input type="checkbox" class="sndow" value="'+i+'"> '+n+'</label>').join('');
  const fill=(id,list,def)=>{
    document.getElementById(id).innerHTML=(list||[]).map((n,i)=>
      '<option value="'+i+'"'+(i===def?' selected':'')+'>'+n.replace(/_/g,' ')+'</option>').join('');
  };
  fill('snType',names.clean_type,2); fill('snFan',names.fan,1); fill('snMop',names.mop_water,1);
  const btn=document.getElementById('snAdd');
  btn.onclick=()=>{
    const t=document.getElementById('snTime').value.split(':');
    if(t.length<2){ toast('pick a time','bad'); return; }
    let bits=0;
    document.querySelectorAll('.sndow:checked').forEach(c=>{ bits|=1<<(+c.value); });
    const ids=[...document.querySelectorAll('.snroom:checked')].map(c=>+c.value);
    if(!ids.length){ toast('pick at least one room','bad'); return; }
    btn.disabled=true;
    fetch('/api/schedule',{method:'POST',headers:{'Content-Type':'application/json'},
      body:JSON.stringify({action:'add',hour:+t[0],minute:+t[1],week_bits:bits,rooms:ids,
        map_id:(roomSetView&&roomSetView.map_id),
        clean_type:+document.getElementById('snType').value,
        fan:+document.getElementById('snFan').value,
        mop_water:+document.getElementById('snMop').value})})
      .then(r=>r.json())
      .then(j=>{ schToast(j,'schedule added'); btn.disabled=false; loadSchedules(); })
      .catch(()=>{ toast('error, check the list before you add it again','bad');
                   btn.disabled=false; loadSchedules(); });
  };
}

// --- cleaning settings. Each control writes only its own field: the robot
// treats an absent submessage as "no change", so sending the whole set every
// time would overwrite values the user never touched.
const SET_FIELDS=[['clean_type','Mode'],['fan','Suction'],
                  ['mop_water','Water'],['clean_extent','Extent']];
function loadSettings(){
  fetch('/api/settings').then(r=>r.json()).then(j=>{
    const box=document.getElementById('setList'); box.innerHTML='';
    if(!j.ok){ set('setState', j.error||'unavailable'); return; }
    set('setState','on the bus');
    SET_FIELDS.forEach(([key,label])=>{
      const cur=j.settings[key], names=j.names[key]||[];
      const row=document.createElement('div'); row.className='row';
      const opts=names.map((n,i)=>'<option value="'+i+'"'+(i===cur?' selected':'')+'>'
        +n.replace(/_/g,' ')+'</option>').join('');
      row.innerHTML='<span class="k">'+label+'</span><span class="v">'
        +'<select data-key="'+key+'">'+opts+'</select></span>';
      box.appendChild(row);
    });
    box.querySelectorAll('select[data-key]').forEach(sel=>{
      sel.onchange=()=>{
        const body={}; body[sel.dataset.key]=+sel.value;
        sel.disabled=true;
        fetch('/api/settings',{method:'POST',headers:{'Content-Type':'application/json'},
          body:JSON.stringify(body)})
          .then(r=>r.json())
          .then(j=>{ toast(j.ok?(sel.dataset.key+' set'):(j.error||'failed')); loadSettings(); })
          .catch(()=>{ toast('error'); sel.disabled=false; });
      };
    });
  }).catch(()=>set('setState','error'));
}

// --- quiet hours. Three values that only mean anything together, so this one
// posts on a button rather than on change: half a window is not a setting.
function hhmm(t){ return String(t.hour).padStart(2,'0')+':'+String(t.minute).padStart(2,'0'); }
function loadDnd(){
  fetch('/api/undisturbed').then(r=>r.json()).then(j=>{
    if(!j.ok){ set('dndState', j.error||'unavailable'); return; }
    const u=j.undisturbed;
    set('dndState', (u.enabled?j.window:'off') + (j.active_now?' · quiet now':''));
    document.getElementById('dndOn').checked=!!u.enabled;
    document.getElementById('dndFrom').value=hhmm(u.begin);
    document.getElementById('dndTo').value=hhmm(u.end);
  }).catch(()=>set('dndState','error'));
}
document.getElementById('dndSave').onclick=()=>{
  const b=document.getElementById('dndSave');
  const parse=id=>{
    const v=document.getElementById(id).value||'00:00', p=v.split(':');
    return {hour:+p[0], minute:+p[1]};
  };
  b.disabled=true;
  fetch('/api/undisturbed',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({enabled:document.getElementById('dndOn').checked,
                         begin:parse('dndFrom'), end:parse('dndTo')})})
    .then(r=>r.json())
    .then(j=>{ toast(j.ok?'quiet hours set':(j.error||'failed')); loadDnd(); })
    .catch(()=>toast('error'))
    .finally(()=>{ b.disabled=false; });
};

// --- automatic dust emptying. Writes on change, like the other switches;
// it is one boolean and a confirmation step would just be in the way.
function loadDust(){
  fetch('/api/dust').then(r=>r.json()).then(j=>{
    if(!j.ok){ set('dustState', j.error||'unavailable'); return; }
    const d=j.dust;
    set('dustState', d.enabled?'on':'off');
    document.getElementById('dustOn').checked=!!d.enabled;
    set('dustHow', j.how||j.mode_name||('mode '+d.mode));
    document.getElementById('dustMode').value=String(d.mode);
    document.getElementById('dustTask').value=d.task;
    document.getElementById('dustMin').value=d.minutes;
  }).catch(()=>set('dustState','error'));
}
document.getElementById('dustSave').onclick=()=>{
  const b=document.getElementById('dustSave'); b.disabled=true;
  const mode=+document.getElementById('dustMode').value;
  fetch('/api/dust',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({mode, task:+document.getElementById('dustTask').value,
                         minutes:+document.getElementById('dustMin').value})})
    .then(r=>r.json())
    .then(j=>{ toast(j.ok?('empty '+(j.how||'set')):(j.error||'failed'), j.ok?'ok':'bad'); loadDust(); })
    .catch(()=>toast('error','bad'))
    .finally(()=>{ b.disabled=false; });
};
document.getElementById('dustOn').onchange=e=>{
  const cb=e.target; cb.disabled=true;
  fetch('/api/dust',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({enabled:cb.checked})})
    .then(r=>r.json())
    .then(j=>{ toast(j.ok?('auto empty '+(cb.checked?'on':'off')):(j.error||'failed')); loadDust(); })
    .catch(()=>toast('error'))
    .finally(()=>{ cb.disabled=false; });
};

// --- mop wash frequency. The interval unit follows the trigger, so the label
// changes with the select rather than after the save.
function washUnitLabel(){
  const m=+document.getElementById('washMode').value;
  set('washUnit', m===2?'m²':(m===1?'min':'rooms'));
}
document.getElementById('washMode').onchange=washUnitLabel;
function loadWash(){
  fetch('/api/wash').then(r=>r.json()).then(j=>{
    if(!j.ok){ set('washState', j.error||'unavailable'); return; }
    const w=j.wash;
    set('washState', (j.mode_name||'')+' · every '+w.interval);
    set('washMission', w.in_mission?'washes mid-run':'only at the end');
    document.getElementById('washMode').value=String(w.mode);
    document.getElementById('washInterval').value=w.interval;
    document.getElementById('washDur').value=String(w.duration);
    washUnitLabel();
  }).catch(()=>set('washState','error'));
}
document.getElementById('washSave').onclick=()=>{
  const b=document.getElementById('washSave'); b.disabled=true;
  fetch('/api/wash',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({mode:+document.getElementById('washMode').value,
                         interval:+document.getElementById('washInterval').value,
                         duration:+document.getElementById('washDur').value})})
    .then(r=>r.json())
    .then(j=>{ toast(j.ok?'wash frequency set':(j.error||'failed'), j.ok?'ok':'bad'); loadWash(); })
    .catch(()=>toast('error','bad'))
    .finally(()=>{ b.disabled=false; });
};

// --- mop dry. cfg 0 is off and cannot be encoded, so the select offers two.
function loadDry(){
  fetch('/api/dry').then(r=>r.json()).then(j=>{
    if(!j.ok){ set('dryState', j.error||'unavailable'); return; }
    set('dryState', (j.dry.enabled?'on':'off')+' · '+(j.duration_name||''));
    document.getElementById('dryDur').value=String(j.dry.duration);
  }).catch(()=>set('dryState','error'));
  // work 4 is a dry in progress and it is what refuses an empty, so it belongs
  // next to the setting rather than three pages away.
  fetch('/api/station').then(r=>r.json()).then(j=>{
    if(!j.ok){ set('dryDock', j.error||'-'); return; }
    const w=j.station.work;
    set('dryDock', w===4?'drying now':(w===8?'emptying':(w===0?'idle':'work '+w)));
  }).catch(()=>set('dryDock','-'));
}
document.getElementById('dryStop').onclick=()=>{
  const b=document.getElementById('dryStop'); b.disabled=true;
  fetch('/api/station?action=stopdry',{method:'POST'})
    .then(r=>r.json())
    // peripherals re-issues DRY within the second, so a green toast here is not
    // a promise that the dock is free. The status line above is the answer.
    .then(j=>{ toast(j.ok?'stop sent':(j.error||'failed'), j.ok?'ok':'bad'); loadDry(); })
    .catch(()=>toast('error','bad'))
    .finally(()=>{ b.disabled=false; });
};
document.getElementById('drySave').onclick=()=>{
  const b=document.getElementById('drySave'); b.disabled=true;
  fetch('/api/dry',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({cfg:+document.getElementById('dryCfg').value,
                         duration:+document.getElementById('dryDur').value})})
    .then(r=>r.json())
    .then(j=>{ toast(j.ok?'dry setting saved':(j.error||'failed'), j.ok?'ok':'bad'); loadDry(); })
    .catch(()=>toast('error','bad'))
    .finally(()=>{ b.disabled=false; });
};

// --- off-peak charging window.
function loadPeak(){
  fetch('/api/peakcharge').then(r=>r.json()).then(j=>{
    if(!j.ok){ set('peakState', j.error||'unavailable'); return; }
    const p=j.peak_charge;
    set('peakState', (p.enabled?'on':'off')+' · '+(j.window||''));
    document.getElementById('peakOn').checked=!!p.enabled;
    document.getElementById('peakFrom').value=hhmm({hour:p.start_hour,minute:p.start_minute});
    document.getElementById('peakTo').value=hhmm({hour:p.end_hour,minute:p.end_minute});
  }).catch(()=>set('peakState','error'));
}
document.getElementById('peakSave').onclick=()=>{
  const b=document.getElementById('peakSave'); b.disabled=true;
  const f=(document.getElementById('peakFrom').value||'00:00').split(':');
  const t=(document.getElementById('peakTo').value||'00:00').split(':');
  fetch('/api/peakcharge',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({enabled:document.getElementById('peakOn').checked,
                         start_hour:+f[0], start_minute:+f[1],
                         end_hour:+t[0], end_minute:+t[1]})})
    .then(r=>r.json())
    .then(j=>{ toast(j.ok?'charging window set':(j.error||'failed'), j.ok?'ok':'bad'); loadPeak(); })
    .catch(()=>toast('error','bad'))
    .finally(()=>{ b.disabled=false; });
};

// --- spot clean. Its own endpoint, not /api/command: the method carries a
// param and handleCommand sends none.
document.getElementById('spotGo').onclick=()=>{
  const b=document.getElementById('spotGo'); b.disabled=true;
  set('spotState','starting');
  fetch('/api/spotclean',{method:'POST'})
    .then(r=>r.json())
    .then(j=>{ toast(j.ok?('spot clean via '+(j.bus||'?')):(j.error||'failed'), j.ok?'ok':'bad');
               set('spotState', j.ok?'sent':'failed'); })
    .catch(()=>{ toast('error','bad'); set('spotState','error'); })
    .finally(()=>{ b.disabled=false; });
};

// --- voice volume.
function loadVolume(){
  fetch('/api/volume').then(r=>r.json()).then(j=>{
    if(j.volume===null||j.volume===undefined){ set('volState', j.note||'unreadable'); return; }
    set('volState', j.volume===0?'silent':j.volume+' of 100');
    document.getElementById('volRange').value=j.volume;
    set('volNum', String(j.volume));
  }).catch(()=>set('volState','error'));
}
document.getElementById('volRange').oninput=e=>set('volNum', e.target.value);
document.getElementById('volSave').onclick=()=>{
  const b=document.getElementById('volSave');
  b.disabled=true;
  fetch('/api/volume',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({volume:+document.getElementById('volRange').value})})
    .then(r=>r.json())
    .then(j=>{ toast(j.ok?'volume set':(j.error||'failed')); loadVolume(); })
    .catch(()=>toast('error'))
    .finally(()=>{ b.disabled=false; });
};

// --- the switch block. One POST per switch, carrying only that switch: the
// robot merges what it is sent, and sending the whole block back would write
// every switch on every click including the ones that cannot be read.
function loadUni(){
  fetch('/api/unisettings').then(r=>r.json()).then(j=>{
    const box=document.getElementById('uniList'); box.innerHTML='';
    if(!j.ok){ set('uniState', j.error||'unavailable'); return; }
    let known=0;
    j.fields.forEach(f=>{
      const cur=j.settings[f.name];
      if(cur!==null&&cur!==undefined) known++;
      const row=document.createElement('div'); row.className='row';
      // A switch the robot does not store is not a switch with an unknown
      // value. It was set on hardware and nothing changed anywhere in
      // user_config.yaml, so it gets said plainly instead of a live-looking box.
      const dead=f.mapped===false;
      if(dead) row.style.opacity='.5';
      row.innerHTML='<span class="k">'+f.name.replace(/_sw$/,'').replace(/_/g,' ')
        +'<br><span style="font-size:.72rem;opacity:.6">'+f.desc+'</span></span>'
        +'<span class="v"><label class="lbl"><input type="checkbox" data-sw="'+f.name+'"'
        +(cur===true?' checked':'')+(dead?' disabled':'')+'> '
        +(dead?'no readback':'on')+'</label></span>';
      box.appendChild(row);
    });
    const dead=j.fields.filter(f=>f.mapped===false).length;
    set('uniState', known+' of '+j.fields.length+' readable'
      +(dead?', '+dead+' write-only':''));
    const dust=j.settings.dust_full_remind;
    if(dust!==null&&dust!==undefined) document.getElementById('uniDust').value=dust;
    box.querySelectorAll('input[data-sw]').forEach(cb=>{
      cb.onchange=()=>{
        const body={switches:{}}; body.switches[cb.dataset.sw]=cb.checked;
        cb.disabled=true;
        fetch('/api/unisettings',{method:'POST',headers:{'Content-Type':'application/json'},
          body:JSON.stringify(body)})
          .then(r=>r.json())
          .then(j=>{ toast(j.ok?(cb.dataset.sw+(cb.checked?' on':' off')):(j.error||'failed')); loadUni(); })
          .catch(()=>{ toast('error'); cb.disabled=false; });
      };
    });
  }).catch(()=>set('uniState','error'));
}
document.getElementById('uniDustSave').onclick=()=>{
  const b=document.getElementById('uniDustSave');
  b.disabled=true;
  fetch('/api/unisettings',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({dust_full_remind:+document.getElementById('uniDust').value})})
    .then(r=>r.json())
    .then(j=>{ toast(j.ok?'reminder set':(j.error||'failed')); loadUni(); })
    .catch(()=>toast('error'))
    .finally(()=>{ b.disabled=false; });
};

// --- consumables. Read-only on purpose; see consumables.go.
function loadConsumables(){
  fetch('/api/consumables').then(r=>r.json()).then(j=>{
    const box=document.getElementById('conList'); box.innerHTML='';
    if(!j.ok){ set('conState', j.error||'unavailable'); return; }
    let low=0;
    j.parts.forEach(p=>{
      if(p.attention) low++;
      const row=document.createElement('div'); row.className='row';
      let right='-';
      if(p.percent_left!==null&&p.percent_left!==undefined){
        const hrs=Math.round(p.left_minutes/60);
        right=p.percent_left+'% left · '+hrs+' h';
      } else if(p.total_minutes!==null&&p.total_minutes!==undefined){
        right=p.total_minutes+' min · no pair';
      } else if(p.left_minutes!==null&&p.left_minutes!==undefined){
        right=p.left_minutes+' min · no pair';
      }
      row.innerHTML='<span class="k">'+p.name+' <span class="tag">'+p.where+'</span></span>'
        +'<span class="v'+(p.attention?' hit':'')+'">'+right+'</span>';
      box.appendChild(row);
      (p.notes||[]).forEach(n=>{
        const d=document.createElement('div'); d.className='note'; d.textContent=n; box.appendChild(d);
      });
    });
    set('conState', low?(low+' need attention'):'all above 10%');
    const t=j.totals||{};
    document.getElementById('conTotals').textContent=
      'Lifetime: '+(t.area_m2||0)+' m2 over '+(t.cleans||0)+' cleans, '
      +Math.round((t.duration_minutes||0)/60)+' h. '
      +(t.area_m2_since_bag_change!=null ? t.area_m2_since_bag_change+' m2 since the bag was changed.' : '');
  }).catch(()=>set('conState','error'));
}

// --- clock. The robot has no NTP and no cloud to ask, so the browser is the
// time source: whatever device is driving the robot already knows the time.
function loadClock(){
  fetch('/api/time').then(r=>r.json()).then(j=>{
    if(!j.ok){ set('clkState','unavailable'); return; }
    const sys=new Date(j.epoch_ms), skew=Math.round((Date.now()-j.epoch_ms)/1000);
    set('clkState', sys.toLocaleString()+(j.plausible?'':' \u00b7 UNSET')
      +(Math.abs(skew)>60?' \u00b7 '+skew+'s off this device':''));
    set('clkDrift', j.rtc_drift_seconds==null ? 'no RTC read'
      : j.rtc_drift_seconds+'s vs system');
  }).catch(()=>set('clkState','error'));
}
document.getElementById('clkSync').onclick=()=>{
  const b=document.getElementById('clkSync'); b.disabled=true;
  fetch('/api/time?epoch_ms='+Date.now(),{method:'POST'})
    .then(r=>r.json())
    .then(j=>{ toast(j.ok?'clock set, RTC written':(j.error||'failed')); loadClock(); })
    .catch(()=>toast('error'))
    .finally(()=>{ b.disabled=false; });
};

// --- per-room settings. Sent as one batch on Save rather than per control:
// a map edit is a heavier operation than a clean-parameter change, and firing
// one per dropdown while somebody works down eight rooms is unkind to it.
let roomSetNames=null, roomSetView=null;
function loadRoomSettings(){
  fetch('/api/roomsettings').then(r=>r.json()).then(j=>{
    const box=document.getElementById('roomSetList'); box.innerHTML='';
    if(!j.ok){ set('roomSetState', j.error||'unavailable'); return; }
    roomSetNames=j.names; roomSetView=j.view; drawSnRooms();
    set('roomSetState', j.view.map_name+' \u00b7 '+j.view.rooms.length+' rooms');
    document.getElementById('roomCustom').checked=!!j.view.custom_enable;
    j.view.rooms.forEach(rm=>{
      const p=rm.params||{clean_type:0,fan:0,mop_water:0,clean_extent:0,clean_times:1};
      const d=document.createElement('div'); d.className='card';
      d.style.margin='8px 0'; d.style.padding='8px 10px';
      const sel=(key,cur)=>'<select data-room="'+rm.ID+'" data-key="'+key+'">'
        +(j.names[key]||[]).map((n,i)=>'<option value="'+i+'"'+(i===cur?' selected':'')+'>'
          +n.replace(/_/g,' ')+'</option>').join('')+'</select>';
      d.innerHTML='<div class="row"><span class="k">'+rm.name+'</span>'
        +'<span class="v">order <input type="number" min="0" max="8" style="width:3.5em"'
        +' data-room="'+rm.ID+'" data-key="order" value="'+(rm.order||0)+'"></span></div>'
        +'<div class="row"><span class="k">Mode</span><span class="v">'+sel('clean_type',p.clean_type)+'</span></div>'
        +'<div class="row"><span class="k">Suction</span><span class="v">'+sel('fan',p.fan)+'</span></div>'
        +'<div class="row"><span class="k">Water</span><span class="v">'+sel('mop_water',p.mop_water)+'</span></div>'
        +'<div class="row"><span class="k">Repeats</span><span class="v">'
        +'<input type="number" min="1" max="3" style="width:3.5em" data-room="'+rm.ID
        +'" data-key="clean_times" value="'+(p.clean_times||1)+'"></span></div>';
      box.appendChild(d);
    });
    // Rename is its own edit - a RoomDesc, not a RoomsCustom - so it commits on
    // blur rather than waiting for the Save button, which sends parameters.
    // Merge picker, built from the same room list.
    const mb=document.getElementById('mergeList'); mb.innerHTML='';
    j.view.rooms.forEach(rm=>{
      const row=document.createElement('div'); row.className='row';
      row.innerHTML='<span class="k"><label class="lbl"><input type="checkbox" class="mrg" value="'
        +rm.ID+'"> '+rm.name+'</label></span><span class="v">#'+rm.ID+'</span>';
      mb.appendChild(row);
    });
    set('mergeState','pick two or more');
    box.querySelectorAll('input.rname').forEach(el=>{
      const was=el.value;
      el.onblur=()=>{
        const name=el.value.trim();
        if(!name||name===was){ el.value=was; return; }
        fetch('/api/roomrename',{method:'POST',headers:{'Content-Type':'application/json'},
          body:JSON.stringify({id:+el.dataset.room,name:name})})
          .then(r=>r.json())
          .then(j=>{ schToast(j,'renamed'); loadRoomSettings(); })
          .catch(()=>toast('error'));
      };
      el.onkeydown=e=>{ if(e.key==='Enter') el.blur(); };
    });
  }).catch(()=>set('roomSetState','error'));
}
function mapRevert(action,label){
  return ()=>{
    fetch('/api/maprevert?action='+action,{method:'POST'})
      .then(r=>r.json())
      .then(j=>{ toast(j.ok?label:(j.error||'failed')); loadRoomSettings(); })
      .catch(()=>toast('error'));
  };
}
document.getElementById('mapUndo').onclick=mapRevert('undo','undid last edit');
document.getElementById('mapDone').onclick=mapRevert('done','edit session closed');
document.getElementById('mergeGo').onclick=()=>{
  const ids=[...document.querySelectorAll('input.mrg:checked')].map(e=>+e.value);
  if(ids.length<2){ toast('pick at least two rooms'); return; }
  if(!confirm('Merge rooms '+ids.join(', ')+'? This rewrites the room map.')) return;
  const b=document.getElementById('mergeGo'); b.disabled=true;
  set('mergeState','merging...');
  fetch('/api/roomsmerge',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({rooms:ids})})
    .then(r=>r.json())
    .then(j=>{ toast(j.ok?'merged':(j.error||'failed'));
               set('mergeState', j.ok?'merged':(j.error||'failed')); loadRoomSettings(); })
    .catch(()=>{ toast('error'); set('mergeState','error'); })
    .finally(()=>{ b.disabled=false; });
};
document.getElementById('roomSetSave').onclick=()=>{
  if(!roomSetView) return;
  const by={};
  roomSetView.rooms.forEach(rm=>{
    const p=rm.params||{};
    by[rm.ID]={ID:rm.ID,order:rm.order||0,params:{
      clean_type:p.clean_type||0, fan:p.fan||0, mop_water:p.mop_water||0,
      corner_clean:p.corner_clean||0, clean_extent:p.clean_extent||0,
      clean_times:p.clean_times||1}};
  });
  document.querySelectorAll('#roomSetList [data-room]').forEach(el=>{
    const r=by[+el.dataset.room]; if(!r) return;
    if(el.dataset.key==='order') r.order=+el.value;
    else r.params[el.dataset.key]=+el.value;
  });
  const btn=document.getElementById('roomSetSave'); btn.disabled=true;
  fetch('/api/roomsettings',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({rooms:Object.values(by),
      custom_enable:document.getElementById('roomCustom').checked})})
    .then(r=>r.json())
    .then(j=>{ schToast(j,'room settings saved'); loadRoomSettings(); })
    .catch(()=>toast('error'))
    .finally(()=>{ btn.disabled=false; });
};

// --- drawing keep-out zones on the map.
//
// Zones are held in world metres, not pixels, so they survive a map redraw and
// go to the robot in the units it wants. The pointer gives client pixels, which
// go through the image box, then the flip, then the map frame - the same chain
// the dock marker validated, run backwards.
let zoneDraft=null, zoneList=null, zoneFrame=null, zoneDrag=null;

function zoneToWorld(ev){
  const img=document.getElementById('map'), r=img.getBoundingClientRect();
  if(!zoneFrame||!r.width||!r.height) return null;
  // Clamped because the pointer is captured: a drag that ends past the edge of
  // the image should give a zone that stops at the edge, not one off the map.
  const clamp=(v,hi)=>v<0?0:(v>hi?hi:v);
  let px=clamp((ev.clientX-r.left)/r.width*zoneFrame.width, zoneFrame.width);
  let py=clamp((ev.clientY-r.top)/r.height*zoneFrame.height, zoneFrame.height);
  // Undo the render flip before converting - the PNG is mirrored, the
  // coordinates are not.
  if(mapFlipMode==='h'||mapFlipMode==='both') px=zoneFrame.width-px;
  if(mapFlipMode==='v'||mapFlipMode==='both') py=zoneFrame.height-py;
  return {x: px*zoneFrame.resolution+zoneFrame.origin_x,
          y: py*zoneFrame.resolution+zoneFrame.origin_y};
}

// zoneToSvg is zoneToWorld run forwards, for drawing the drag as it happens.
// Same transform as the overlay, which the dock marker validated.
function zoneToSvg(p){
  if(!zoneFrame) return null;
  let px=(p.x-zoneFrame.origin_x)/zoneFrame.resolution;
  let py=(p.y-zoneFrame.origin_y)/zoneFrame.resolution;
  if(mapFlipMode==='h'||mapFlipMode==='both') px=zoneFrame.width-px;
  if(mapFlipMode==='v'||mapFlipMode==='both') py=zoneFrame.height-py;
  return {x:px, y:py};
}

// zonePreview draws the rubber band. Without it the drag has no feedback at
// all, so a gesture that did nothing and a gesture that was stolen by the
// browser looked exactly alike.
function zonePreview(a,b){
  const svg=document.getElementById('mapOv');
  const old=document.getElementById('zonePrev');
  if(old) old.remove();
  if(!a||!b) return;
  const p=zoneToSvg(a), q=zoneToSvg(b);
  if(!p||!q) return;
  const el=zoneDrag&&zoneDrag.kind==='wall'||zoneDrag&&zoneDrag.kind==='split'
    ? '<line id="zonePrev" x1="'+p.x.toFixed(1)+'" y1="'+p.y.toFixed(1)
      +'" x2="'+q.x.toFixed(1)+'" y2="'+q.y.toFixed(1)
      +'" stroke="#ff5c5c" stroke-width="2" stroke-dasharray="4 3"/>'
    : '<rect id="zonePrev" x="'+Math.min(p.x,q.x).toFixed(1)+'" y="'+Math.min(p.y,q.y).toFixed(1)
      +'" width="'+Math.abs(q.x-p.x).toFixed(1)+'" height="'+Math.abs(q.y-p.y).toFixed(1)
      +'" fill="#ff5c5c" fill-opacity="0.2" stroke="#ff5c5c" stroke-width="1.2"'
      +' stroke-dasharray="4 3"/>';
  svg.insertAdjacentHTML('beforeend', el);
}

function zoneMapEvents(){
  const img=document.getElementById('map');
  img.style.touchAction='none';
  // Belt and braces with draggable="false" and the CSS: Safari still starts a
  // drag from an img on some paths, and this is the event that would do it.
  img.addEventListener('dragstart',ev=>ev.preventDefault());
  img.addEventListener('pointerdown',ev=>{
    const kind=document.getElementById('zoneKind').value;
    if(!kind) return;
    ev.preventDefault();
    // Both of these used to fail silently, which looks the same as a broken
    // drag. The frame comes from the overlay, and a layer with its own frame
    // would put the zone somewhere else entirely.
    if(!mapLayerMain){ toast('switch to Rooms or Occupancy to draw','bad'); return; }
    if(!zoneFrame){ toast('turn the overlay on first','bad'); return; }
    // Capture, so a drag that finishes off the edge of the image still counts.
    // Without it the pointerup lands on the page and the zone is lost.
    try{ img.setPointerCapture(ev.pointerId); }catch(e){}
    zoneDrag={kind:kind, a:zoneToWorld(ev), id:ev.pointerId};
  });
  img.addEventListener('pointermove',ev=>{
    if(!zoneDrag) return;
    ev.preventDefault();
    zonePreview(zoneDrag.a, zoneToWorld(ev));
  });
  img.addEventListener('pointercancel',()=>{ zoneDrag=null; zonePreview(null,null); });
  img.addEventListener('pointerup',ev=>{
    if(!zoneDrag) return;
    try{ img.releasePointerCapture(zoneDrag.id); }catch(e){}
    zonePreview(null,null);
    const b=zoneToWorld(ev), a=zoneDrag.a, kind=zoneDrag.kind;
    zoneDrag=null;
    if(!a||!b) return;
    // A tap is not a zone. 15 cm is under the robot's own width.
    if(Math.abs(a.x-b.x)<0.15&&Math.abs(a.y-b.y)<0.15){ toast('drag to size the zone'); return; }
    if(!zoneList) zoneList=[];
    if(kind==='split'){
      // A split is a map edit in its own right, not a zone, so it goes
      // immediately rather than waiting for Save zones.
      const room=+document.getElementById('splitRoom').value;
      if(!room){ toast('pick a room to split'); return; }
      if(!confirm('Split room '+room+' along this line?')) return;
      fetch('/api/roomdivide',{method:'POST',headers:{'Content-Type':'application/json'},
        body:JSON.stringify({room:room,points:[a,b]})})
        .then(r=>r.json())
        .then(j=>{ toast(j.ok?'room split':(j.error||'failed'));
                   if(j.ok){ roomSetView=j.view; drawMap(); drawSnRooms(); } })
        .catch(()=>toast('error'));
      return;
    }
    if(kind==='wall') zoneList.push({kind:'wall',points:[a,b]});
    else zoneList.push({kind:kind,points:[
      {x:a.x,y:a.y},{x:b.x,y:a.y},{x:b.x,y:b.y},{x:a.x,y:b.y}]});
    zoneDraft=true;
    drawOverlay();
    toast(kind+' added - press Save zones');
  });
}

// The split picker only makes sense in split mode, and needs the room list.
document.getElementById('zoneKind').addEventListener('change',()=>{
  const split=document.getElementById('zoneKind').value==='split';
  document.getElementById('splitRow').hidden=!split;
  if(!split) return;
  const sel=document.getElementById('splitRoom');
  const fill=v=>{ sel.innerHTML=(v.rooms||[]).map(r=>'<option value="'+r.id+'">'+r.name+'</option>').join(''); };
  if(roomSetView) fill(roomSetView);
  else fetch('/api/roomsettings').then(r=>r.json())
        .then(j=>{ if(j.ok){ roomSetView=j.view; fill(j.view); drawSnRooms(); } }).catch(()=>{});
});
document.getElementById('zoneUndo').onclick=()=>{
  if(!zoneList||!zoneList.length){ toast('nothing to remove'); return; }
  zoneList.pop(); zoneDraft=true; drawOverlay();
};
document.getElementById('zoneSave').onclick=()=>{
  if(!zoneDraft){ toast('no changes'); return; }
  const b=document.getElementById('zoneSave'); b.disabled=true;
  fetch('/api/zones',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({zones:zoneList||[]})})
    .then(r=>r.json())
    .then(j=>{ toast(j.ok?'zones saved':(j.error||'failed'));
               zoneDraft=false; zoneList=null; drawOverlay(); })
    .catch(()=>toast('error'))
    .finally(()=>{ b.disabled=false; });
};

// --- manual mode page: camera, forward lidar arc, contact sensors, drive.
//
// The lidar view is the forward arc only. A full sweep is the wrong picture
// when steering by hand - what matters is what is in front, at the scale of the
// next second of driving - so this clips to the upper half and to 3 m.
let manOn=false, manTimer=null, manViewOnly=false;
const MAN_RANGE=3.0;

function manLidar(){
  fetch('/api/lidar').then(r=>r.json()).then(j=>{
    const svg=document.getElementById('mlidar');
    if(!j.ok||!j.scan){ svg.innerHTML=''; return; }
    const sc=j.scan, n=sc.ranges.length;
    let pts='', near=99;
    for(let i=0;i<n;i++){
      const r=sc.ranges[i];
      if(!isFinite(r)||r<sc.range_min||r>MAN_RANGE) continue;
      const a=(sc.angles&&sc.angles.length===n)?sc.angles[i]:sc.angle_min+i*sc.angle_increment;
      const p=lidProject(a, r/MAN_RANGE);
      if(p[1]>0.02) continue;              // behind the robot
      if(Math.abs(p[0])<0.5 && r<near) near=r;
      pts+='<circle cx="'+p[0].toFixed(4)+'" cy="'+p[1].toFixed(4)+'" r="0.014"/>';
    }
    svg.innerHTML='<path d="M -1 0 A 1 1 0 0 1 1 0" fill="none" stroke="#8884" stroke-width="0.008"/>'
      +'<path d="M -0.5 0 A 0.5 0.5 0 0 1 0.5 0" fill="none" stroke="#8883" stroke-width="0.006"/>'
      +'<g fill="var(--accent)">'+pts+'</g>'
      +'<circle cx="0" cy="0" r="0.035" fill="var(--move)"/>';
    set('mAhead', near<90 ? near.toFixed(2)+' m ahead' : 'clear to '+MAN_RANGE+' m');
  }).catch(()=>{});
}

function manSensors(){
  fetch('/api/sensors').then(r=>r.json()).then(j=>{
    if(!j.ok){ set('mBump','no report'); return; }
    const s=j.sensors, hit=[];
    if(s.bump_left) hit.push('BUMP L');
    if(s.bump_right) hit.push('BUMP R');
    if(s.cliff) hit.push('CLIFF '+s.ground_seen+'/'+s.ground_sensors);
    if(s.radar_left) hit.push('radar L');
    if(s.radar_mid) hit.push('radar M');
    if(s.radar_right) hit.push('radar R');
    if(s.front_wall) hit.push('wall ahead');
    if(s.carpet) hit.push('carpet');
    const el=document.getElementById('mBump');
    el.className = hit.length ? 'v hit' : 'v';
    el.textContent = hit.length ? hit.join(' \u00b7 ') : 'clear';
  }).catch(()=>{});
}

function manTick(){
  document.getElementById('mcam').src='/api/camera.jpg?scale=3&q=70&t='+Date.now();
  manLidar(); manSensors();
}

function manualEnter(on,force){
  fetch('/api/manual?on='+(on?1:0)+(force?'&force=1':''),{method:'POST'})
    .then(r=>r.json())
    .then(j=>{
      // Mid-run the server refuses rather than reconfiguring the clean, so the
      // override is a decision the user makes, not something a tab switch does
      // on their behalf.
      if(j.busy){
        if(confirm('Cleaning in progress. Really override and start manual control?')){
          manualEnter(true,true);
          return;
        }
        // Declined. manOn stays false on purpose: leaving the page must not
        // then send the stop that was just refused.
        manOn=false; manViewOnly=true;
        set('manState','view only \u00b7 cleaning in progress');
        return;
      }
      manViewOnly=false;
      set('manState', j.ok ? (on?'on \u00b7 sweep only':'off \u00b7 '+j.clean_type)
                           : (j.error||'failed'));
    })
    .catch(()=>set('manState','error'));
}

function manualPage(active){
  clearInterval(manTimer); manTimer=null;
  if(active===manOn) return;
  manOn=active;
  manualEnter(active);
  // The camera, lidar and sensor reads are read-only shared-memory attaches, so
  // they keep ticking even when the override was declined. Watching costs the
  // robot nothing; only entering the mode does.
  if(active){ manTick(); manTimer=setInterval(()=>{ if(current==='manual') manTick(); },700); }
  else { clearInterval(driveTimer); driveTimer=null; driveDir=null;
         clearTimeout(parkTimer); parkTimer=null; driving=false; manViewOnly=false; }
}
document.getElementById('mLight').onchange=()=>{
  const on=document.getElementById('mLight').checked;
  fetch('/api/camera/light?level='+(on?100:0),{method:'POST'}).catch(()=>toast('light error'));
};

// --- manual drive.
//
// Two things this has to get right, both learned the hard way on hardware.
//
// A held button must stay held. pointerleave fires the moment the cursor drifts
// a pixel off the button, and treating that as a release made the robot stop by
// itself mid-drive. setPointerCapture keeps the events coming to the button
// until the actual pointerup.
//
// And a release must NOT leave remote mode. BRAKE stops the wheels and stays in
// the mode by design; ending the task costs about two seconds to re-enter on
// the next press, which reads exactly like the robot stopping on its own. So
// release brakes, and parking - which is what retracts the mops - runs off an
// idle timer instead.
const PARK_IDLE_MS=4000;
let driveTimer=null, driveDir=null, parkTimer=null, driving=false;

// Both D-pads - Control and Camera - drive the same state, so a press on
// either is the same press. driveSay updates whichever readouts are on screen.
function driveSay(msg){ ['driveState','driveState2'].forEach(id=>set(id,msg)); }
function driveSend(dir,park){
  // Watching a run is free, steering into it is not. Without the mode the
  // robot never entered, a direction still goes out as FunctionalCtrl and
  // fights the clean it is in the middle of.
  if(manViewOnly){ driveSay('view only · not in manual mode'); return Promise.resolve({ok:false}); }
  return fetch('/api/move?dir='+dir+(park?'&park=1':''),{method:'POST'})
    .then(r=>r.json())
    .then(j=>{
      if(!j.ok){ driveSay(j.error||'failed'); return j; }
      driveSay(park?'parked, mops up':(dir==='brake'?'idle':dir+' \u00b7 '+j.bus));
      return j;
    })
    .catch(()=>driveSay('error'));
}
// One press, one command. The vendor app drives this way and the capture on
// 2026-08-07 shows why: 19 direction frames, no brake and no repeat.
function driveStart(dir){
  clearTimeout(parkTimer); parkTimer=null;
  driveDir=dir; driving=true;
  driveSend(dir);
  parkTimer=setTimeout(()=>{ if(driving){ driving=false; driveSend('brake',true); } },PARK_IDLE_MS);
}
function driveRelease(){
  clearInterval(driveTimer); driveTimer=null;
}
function drivePark(){
  clearInterval(driveTimer); driveTimer=null; driveDir=null;
  clearTimeout(parkTimer); parkTimer=null; driving=false;
  driveSend('brake',true);
}
document.querySelectorAll('.dpad button').forEach(b=>{
  const dir=b.dataset.dir;
  if(dir==='brake'){ b.onclick=drivePark; return; }
  b.addEventListener('pointerdown',e=>{
    e.preventDefault();
    driveStart(dir);
  });
  b.addEventListener('contextmenu',e=>e.preventDefault());
});
// Losing the page while driving must not leave it driving, and must still park.
// Leaving the page while it is driving must stop it, not just stop the UI.
window.addEventListener('blur',()=>{ if(driveDir){ driveDir=null; driveSend('brake'); } });
document.addEventListener('visibilitychange',()=>{
  if(document.hidden&&driveDir){ driveDir=null; driveSend('brake'); } });

// --- bus. The mds registry, one record at a time.
//
// The dropdown marks a channel live or not with a filled or hollow dot. Not
// live is a real answer: most of the registry is only published while the thing
// it describes is running, so an empty segment at idle is expected rather than
// broken.
let busTimer=null, busLoaded=false;
function busRender(fields,indent){
  return (fields||[]).map(f=>{
    const pad='  '.repeat(indent);
    if(f.type==='message') return pad+'f'+f.field+'  message\n'+busRender(f.fields,indent+1);
    let v=f.value;
    if(f.type==='packed float32') v='['+v.count+'] '+(v.first||[]).join(' ')+' ...';
    else if(f.type==='string') v=JSON.stringify(v);
    return pad+'f'+f.field+'  '+f.type+'  '+v;
  }).join('\n');
}
function busRead(){
  const c=document.getElementById('busChan').value;
  if(!c) return;
  fetch('/api/mds?c='+encodeURIComponent(c)).then(r=>r.json()).then(j=>{
    const out=document.getElementById('busOut');
    if(!j.ok){ set('busState', j.error||'failed'); out.textContent=''; return; }
    set('busState', j.bytes+' bytes');
    out.textContent=busRender(j.fields,0);
  }).catch(()=>set('busState','error'));
}
function busPage(active){
  clearInterval(busTimer); busTimer=null;
  if(!active) return;
  if(!busLoaded){
    busLoaded=true;
    fetch('/api/mds').then(r=>r.json()).then(j=>{
      const sel=document.getElementById('busChan');
      (j.channels||[]).forEach(c=>{
        const o=document.createElement('option');
        o.value=c.name;
        o.textContent=(c.live?'● ':'○ ')+c.name.replace('eros.proto.msg.','');
        sel.appendChild(o);
      });
      busRead();
    }).catch(()=>set('busState','channel list failed'));
  } else busRead();
  if(document.getElementById('busLive').checked){
    busTimer=setInterval(()=>{ if(current==='bus') busRead(); },1000);
  }
}
document.getElementById('busRead').onclick=busRead;
document.getElementById('busChan').onchange=busRead;
document.getElementById('busLive').onchange=()=>busPage(current==='bus');

// --- lidar. Polar sweep, drawn as SVG so the robot encodes nothing.
//
// Each point carries its own angle (field 13 of the scan), so the sweep is
// drawn from those rather than from angle_min plus i*increment. The two agree
// on this unit, but the per-point array is what the robot itself uses and it
// costs nothing to prefer it.
const lidLive=document.getElementById('lidLive');
let lidTimer=null, lidBusy=false;

// Measured against the room, not derived from the mounting transform.
// Why the two disagree: docs/buses.md.
const lidRot=150, lidMirror=true;
function lidProject(a, r){
  // +angle is counter-clockwise on screen because y is negated below, so a
  // clockwise rotation of the picture subtracts.
  let t=a-lidRot*Math.PI/180;
  if(lidMirror) t=Math.PI-t;
  return [r*Math.cos(t), -r*Math.sin(t)];
}
function loadLidar(){
  if(lidBusy) return;
  lidBusy=true;
  fetch('/api/lidar').then(r=>r.json()).then(j=>{
    const svg=document.getElementById('lidar');
    if(!j.ok){ set('lidInfo', j.error||'unavailable'); svg.innerHTML=''; return; }
    const sc=j.scan, n=sc.ranges.length;
    let hits=0, pts='';
    for(let i=0;i<n;i++){
      const r=sc.ranges[i];
      // A zero range is "no return", not a wall at the origin.
      if(!isFinite(r)||r<sc.range_min||r>sc.range_max) continue;
      hits++;
      const raw=(sc.angles&&sc.angles.length===n)?sc.angles[i]:sc.angle_min+i*sc.angle_increment;
      const p=lidProject(raw, r/sc.range_max);
      pts+='<circle cx="'+p[0].toFixed(4)+'" cy="'+p[1].toFixed(4)+'" r="0.012"/>';
    }
    set('lidInfo', hits+'/'+n+' returns \u00b7 '+sc.range_max.toFixed(1)+' m max \u00b7 '
      +(sc.age<2?'live':sc.age.toFixed(0)+'s old'));
    // Heading marker, fixed at 12 o'clock. It is the reference the scan is
    // rotated onto; computing it would point at the sensor's zero and mislead.
    const h=[0,-0.86];
    svg.innerHTML='<circle cx="0" cy="0" r="0.985" fill="none" stroke="#8884" stroke-width="0.006"/>'
      +'<circle cx="0" cy="0" r="0.49" fill="none" stroke="#8883" stroke-width="0.004"/>'
      +'<g fill="var(--accent)">'+pts+'</g>'
      +'<line x1="0" y1="0" x2="'+h[0].toFixed(4)+'" y2="'+h[1].toFixed(4)
      +'" stroke="var(--move)" stroke-width="0.014"/>'
      +'<circle cx="0" cy="0" r="0.03" fill="var(--move)"/>';
  }).catch(e=>set('lidInfo','error')).finally(()=>{ lidBusy=false; });
}
function lidarTick(){
  clearInterval(lidTimer); lidTimer=null;
  if(lidLive.checked) lidTimer=setInterval(()=>{ if(current==='lidar') loadLidar(); },1000);
}
lidLive.onchange=lidarTick;
lidarTick();
document.getElementById('lidOff').onclick=()=>{
  lidLive.checked=false; lidarTick();
  fetch('/api/lidar?power=off').then(()=>set('lidInfo','spun down'));
};

// --- map orientation. The stored PNG is mirrored relative to the real home;
// which axis was settled by eye, so the control stays for re-checking.
const FLIPS=[['h','Mirror'],['none','Raw'],['v','Flip V'],['both','Both']];
let mapFlipMode='h';
(function(){
  const wrap=document.getElementById('mapFlip');
  FLIPS.forEach(([k,label],i)=>{
    const b=document.createElement('button');
    b.textContent=label; b.className=i===0?'on':'';
    b.onclick=()=>{ [...wrap.children].forEach(c=>c.className=''); b.className='on';
                    mapFlipMode=k; drawMap(); };
    wrap.appendChild(b);
  });
})();

refresh(); setInterval(refresh,15000);
