Bugs/Fixes Needed:
The bot takes several seconds to play music after the play command is used. Most bots can play music instantaneously.
This also applies when a song is skipped. It doesn't take quite as long, however there's a 2-3 second or so gap in playback. This also occurs when a song ends naturally.
After skipping a track the track that plays next doesn't get a message sent showing it's currently playing
I've been going through the bot-commands channel and finding songs my usual bot didn't match correctly based on the input query and testing them. Orpheus does better with some queries, however struggles with some of the same ones as well. Our search is definitely better, but not quite as good as I'd like it to be
The matches shown 

Here is a list of all song queries I ran that didn't give the expected result.
Format: Query Text | Produced Result | Expected Result
it girl | "IT GIRL" by Aliyah's Interlude | It Girl by Jason Derulo
trumpets | TRUMPETS by _BY.ALEXANDER | Trumpets by Jason Derulo
ninja | Ninja by Soprano | Ninja by Young Thug
Open Arms | Opens Arms (feat. Travis Scott) by SZA | Open Arms by Journey
bonfire | Bonfire by KSHMR | Bonfire by Childish Gambino OR Bonfire by Knife Party

Features Needed:
/remove command with parameter for queue position of song to be removed
Our messages are a little bland. Need to add a color to the side (Purple, unless it's an error then red, or if it's something positive then green)
Could we add the album art for a track to the message sent when it's queued, as well as the message that sends when it starts playing?
Have a message that's kept always at the bottom of the channel used for commands (pick the channel the bot first joined from) that shows the currently playing song, instead of sending a new message every time. Just update that message, and whenever a message is sent in the channel remove it and put it back at the bottom.
Permissions system (per-user and per-role) managed through settings. Admin perms in server required to use unless given perms through the bot itself.

Please note I did these tests without using Docker, and prior to task 2.21b being completed. 