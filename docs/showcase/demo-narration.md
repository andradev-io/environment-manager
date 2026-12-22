# Narration for the demo videos

Four videos in `media/` (narrated; `record.sh` produces them silent): the main demo (`demo.mp4`, `demo.pt.mp4`) and the optional config server integration (`demo-config-server.mp4`, `demo-config-server.pt.mp4`). Give a voice platform one video plus that video's instructions and script. The times match the video's steps; change them when the video is recorded again.

`lab/demo/narrate.sh` speaks them with en-US-BrianMultilingual and, for Portuguese, en-AU-WilliamMultilingual. They were first sized for the Clipchamp voice "Derek Multilingual" (about 3 words per second in English, 2.5 in Portuguese), to run almost without pauses.

## Main demo, English (`demo.mp4`, 2:35)

### Instructions for the platform

> Add an English voice-over to this video. Calm, clear, friendly technical tone, like a colleague showing their setup; not an advertisement. Keep the narration continuous, with pauses of about 1.5 seconds at most. Start each paragraph at its timestamp and finish it before the next one. Do not read the timestamps aloud. No music. Do not add captions: the video already has titles.

### Script

[0:00]
This is environment manager: one tool for your variables, your secrets and your machines.

[0:06]
We are running on a few throwaway machines. We begin on the server, creating the admin account for the web panel. It asks for a password and sets up an authenticator code, hidden here. With the account ready, it is time to start the machines.

[0:23]
Next, one compose command starts the server and a laptop. A few seconds later, both containers are up, and we have a small network to play with. The server will run the web panel, and keep track of the machines that belong to it. The laptop is an ordinary user machine that has not yet been introduced to it. So, let us introduce them.

[0:47]
On the server, we invite the laptop. The join code works only once and expires. Editing the hosts file is an extra permission we choose to grant. Now we switch machines.

[0:59]
On the laptop, we join with that code. The laptop connects out to the server, over an encrypted connection tied to that server's certificate, and stays bound to it. The status command confirms the parent, the role and what that parent is allowed to do. There is no remote command execution. The laptop needs no open port, because it always starts the connection itself. Now let us check the panel.

[1:24]
In the browser, the panel now lists the laptop as online, with the profiles it already has. The laptop sent that list itself.

[1:33]
Back on the laptop, we create a development profile with an API address, and activate it. The variable now exists in this shell only. Other shells are untouched, and deactivating puts things back the way they were, so here the variable is empty again. Next, something more sensitive: a secret value.

[1:52]
We put a token into go pass, then give the profile a reference to it. The profile never holds the value: it is read from go pass at the moment of activation. Here it is, in the shell, for this demo only. That way, the profile is safe to copy around, and the panel can never reveal the secret.

[2:14]
From the panel, we set a variable on the laptop's local profile. Values stay masked, and revealing one would ask for a fresh authenticator code.

[2:25]
And on the laptop, it is already there. One server, your machines, and the environment you expect in each shell.

## Main demo, Português (Brasil) (`demo.pt.mp4`, 2:37)

### Instruções para a plataforma

> Adicione uma narração em português do Brasil a este vídeo. Tom técnico, calmo, claro e simpático, como um colega mostrando o próprio ambiente; não é um anúncio. Mantenha a narração contínua, com pausas de no máximo 1,5 segundo. Comece cada parágrafo no horário indicado e termine antes do próximo. Não leia os horários em voz alta. Sem música. Não adicione legendas: o vídeo já tem títulos.

### Roteiro

[0:00]
Este é o environment manager: uma ferramenta para variáveis, segredos e máquinas.

[0:06]
Tudo aqui roda em máquinas descartáveis. Começamos no servidor, criando a conta de administrador do painel web. Ele pede uma senha e configura um código autenticador, ocultado aqui. Conta pronta, vamos subir as máquinas.

[0:24]
Um único comando do compose sobe o servidor e um notebook. Em poucos segundos, os dois contêineres estão no ar, e temos uma pequena rede para brincar. O servidor vai rodar o painel web. O notebook é uma máquina comum, que ainda não foi apresentada a ele. Então, vamos apresentar os dois.

[0:48]
No servidor, convidamos o notebook. O código de entrada vale uma única vez e expira. Editar o arquivo hosts é uma permissão extra, opcional. Agora, trocamos de máquina.

[1:01]
No notebook, entramos com esse código. É ele que se conecta ao servidor, por um canal criptografado e preso ao certificado do servidor, e fica vinculado a ele. O status mostra o servidor, o papel e as permissões. Não existe execução remota de comandos, e o notebook não precisa de porta aberta. Vamos ao painel.

[1:25]
No navegador, o painel já mostra o notebook online, com os perfis que ele tem. Foi o próprio notebook que enviou essa lista.

[1:35]
De volta ao notebook, criamos um perfil de desenvolvimento com o endereço de uma API e ativamos. A variável vale só neste shell. Os outros não mudam, e ao desativar tudo volta como era: a variável fica vazia de novo. Agora, um segredo.

[1:54]
Guardamos um token no go pass e damos ao perfil apenas uma referência. O valor nunca fica no perfil: é lido do go pass na hora da ativação. Aqui está ele no shell, só nesta demonstração. Assim, copiar o perfil não leva o segredo junto, e o painel nunca o revela.

[2:17]
Pelo painel, definimos uma variável no perfil local do notebook. Os valores aparecem mascarados, e revelar um pediria um novo código autenticador.

[2:27]
E no notebook, ela já está lá. Um servidor, suas máquinas e o ambiente certo em cada shell.

## Config server integration (optional), English (`demo-config-server.mp4`, 0:50)

### Instructions for the platform

> Add an English voice-over to this video. Calm, clear, friendly technical tone, like a colleague showing their setup; not an advertisement. Keep the narration continuous, with pauses of about 1.5 seconds at most. Start each paragraph at its timestamp and finish it before the next one. Do not read the timestamps aloud. No music. Do not add captions: the video already has titles.

### Script

[0:00]
An optional extra in environment manager: the config server integration.

[0:06]
Say your team keeps its development settings in a config server. This laptop has no profiles yet, and the API address variable is still empty. Let us bring them into this shell.

[0:19]
In the config server, we open the demo app's development file, add a feature flag to switch on search, and save. The laptop will read it next.

[0:29]
Back on the laptop, we log in to that configuration. The API key goes into the operating system's credential store, never into the profile. We create a profile from it, which fetches the variables and caches them for offline use. Then we activate it. There they are, including the new flag, in this shell only.

## Config server integration (optional), Português (Brasil) (`demo-config-server.pt.mp4`, 0:52)

### Instruções para a plataforma

> Adicione uma narração em português do Brasil a este vídeo. Tom técnico, calmo, claro e simpático, como um colega mostrando o próprio ambiente; não é um anúncio. Mantenha a narração contínua, com pausas de no máximo 1,5 segundo. Comece cada parágrafo no horário indicado e termine antes do próximo. Não leia os horários em voz alta. Sem música. Não adicione legendas: o vídeo já tem títulos.

### Roteiro

[0:00]
Um extra opcional do environment manager: o servidor de configuração.

[0:06]
Imagine que o time guarda ali os ajustes de desenvolvimento. Este notebook não tem nenhum perfil, e a variável da API está vazia. Vamos trazer esses ajustes para este shell, sem copiar e colar.

[0:21]
No servidor de configuração, abrimos o arquivo de desenvolvimento, adicionamos uma feature flag para ligar a busca e salvamos.

[0:31]
No notebook, fazemos login nessa configuração. A chave de API vai para o cofre de credenciais do sistema, nunca para o perfil. Criamos um perfil a partir da configuração, que busca as variáveis e guarda uma cópia para uso offline. Ao ativar, elas estão aqui, junto com a nova flag, só neste shell.
