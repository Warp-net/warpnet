// Russian dictionaries, one module per UI area; keys are the English source text.
import common from "./common";
import settings from "./settings";
import tweets from "./tweets";
import home from "./home";
import messages from "./messages";
import profile from "./profile";
import browse from "./browse";
import service from "./service";
import voices from "./voices";

export default {
  ...common,
  ...service,
  ...tweets,
  ...home,
  ...messages,
  ...profile,
  ...browse,
  ...settings,
  ...voices,
};
